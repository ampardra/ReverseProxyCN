package main

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

const dialTimeout = 4 * time.Second

func main() {
	p, err := loadConfig("config/proxy.json")
	if err != nil {
		log.Fatal(err)
	}
	file, err := os.OpenFile(p.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()
	log.SetOutput(io.MultiWriter(file, os.Stdout))
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC | log.Lmicroseconds)
	http, err := net.Listen("tcp", p.HTTPListen)
	if err != nil {
		log.Fatal(err)
	}
	ssh, err := net.Listen("tcp", p.SSHListen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("event=ready http=%s ssh=%s requests=%d window=%ds", p.HTTPListen, p.SSHListen, p.Rate.Requests, p.Rate.Seconds)
	go receive(ssh, p.tunnel)
	receive(http, p.handleHTTP)
}

func receive(listener net.Listener, handle func(net.Conn, string)) {
	for {
		client, err := listener.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go handle(client, rand.Text()[:12])
	}
}

func fail(client net.Conn, id, status string, cause error) {
	log.Printf("id=%s event=error status=%s cause=%q", id, status[:3], cause.Error())
	body := status + "\n"
	fmt.Fprintf(client, "HTTP/1.1 %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nX-Request-ID: %s\r\nConnection: close\r\n\r\n%s", status, len(body), id, body)
}

func (p *proxy) handleHTTP(client net.Conn, id string) {
	defer client.Close()
	client.SetDeadline(time.Now().Add(30 * time.Second))
	ip, _, _ := net.SplitHostPort(client.RemoteAddr().String())
	log.Printf("id=%s event=accept protocol=http ip=%s", id, ip)
	in := bufio.NewReaderSize(client, 8192)
	req, err := parseRequest(in)
	if err != nil {
		fail(client, id, "400 Bad Request", err)
		return
	}
	log.Printf("id=%s event=received ip=%s method=%s host=%q target=%q", id, ip, req.method, req.host, req.target)
	if !p.limit.allow(ip, time.Now()) {
		fail(client, id, "429 Too Many Requests", fmt.Errorf("quota for %s", ip))
		return
	}
	pool := p.match(req)
	if pool == nil {
		fail(client, id, "404 Not Found", fmt.Errorf("no route"))
		return
	}
	target := pool.next()
	log.Printf("id=%s event=forward upstream=%s", id, target)
	server, err := net.DialTimeout("tcp", target, dialTimeout)
	if err != nil {
		fail(client, id, "502 Bad Gateway", err)
		return
	}
	defer server.Close()
	server.SetDeadline(time.Now().Add(20 * time.Second))
	for _, f := range req.fields {
		if strings.EqualFold(f.name, "Expect") {
			if !strings.EqualFold(f.value, "100-continue") {
				fail(client, id, "417 Expectation Failed", invalid)
				return
			}
			if _, err = io.WriteString(client, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
				return
			}
		}
	}
	if _, err = io.WriteString(server, encodeRequest(req, target, ip, id)); err != nil {
		fail(client, id, "502 Bad Gateway", err)
		return
	}
	if req.length > 0 {
		if _, err = io.CopyN(server, in, req.length); err != nil {
			if err == io.EOF {
				fail(client, id, "400 Bad Request", err)
			} else {
				fail(client, id, "502 Bad Gateway", err)
			}
			return
		}
	}
	out := bufio.NewReaderSize(server, 8192)
	res, err := parseResponse(out)
	if err != nil {
		fail(client, id, "502 Bad Gateway", err)
		return
	}
	log.Printf("id=%s event=response upstream=%s status=%d", id, target, res.code)
	_, err = io.WriteString(client, encodeResponse(res, id))
	var n int64
	if err == nil && req.method != "HEAD" && res.code != 204 && res.code != 304 {
		if res.length >= 0 {
			n, err = io.CopyN(client, out, res.length)
		} else {
			n, err = io.Copy(client, out)
		}
	}
	if err != nil {
		// Once the status line is sent, errors must end the stream.
		log.Printf("id=%s event=relay_error bytes=%d cause=%q", id, n, err)
		return
	}
	log.Printf("id=%s event=done ip=%s method=%s target=%q upstream=%s status=%d bytes=%d", id, ip, req.method, req.target, target, res.code, n)
}

func (p *proxy) tunnel(client net.Conn, id string) {
	defer client.Close()
	log.Printf("id=%s event=ssh_open client=%s upstream=%s", id, client.RemoteAddr(), p.SSHTarget)
	server, err := net.DialTimeout("tcp", p.SSHTarget, dialTimeout)
	if err != nil {
		log.Printf("id=%s event=ssh_error cause=%q", id, err)
		return
	}
	defer server.Close()
	done := make(chan error, 2)
	copyStream := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		dst.(*net.TCPConn).CloseWrite()
		done <- err
	}
	go copyStream(server, client)
	go copyStream(client, server)
	if err := <-done; err != nil {
		log.Printf("id=%s event=ssh_error cause=%q", id, err)
		return
	}
	log.Printf("id=%s event=ssh_close error=%v", id, <-done)
}
