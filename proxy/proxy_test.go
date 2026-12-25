package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func testProxy(t *testing.T) *proxy {
	t.Helper()
	p, err := loadConfig("../config/proxy.json")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFragmentedRequest(t *testing.T) {
	wire := "POST /echo?q=1 HTTP/1.1\r\nHost: SHOP.TEST:8080\r\nX-Test: secret\r\n" +
		"Connection: X-TEST, keep-alive\r\nConnection: Y\r\nY: secret\r\n" +
		"X-Forwarded-For: secret\r\nX-Keep: ok\r\nContent-Length: 4\r\n\r\na\x00bc"
	r := bufio.NewReader(iotest.OneByteReader(strings.NewReader(wire)))
	req, err := parseRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if req.length != 4 || testProxy(t).match(req).next() != "front1:3000" {
		t.Fatal(req)
	}
	body, err := io.ReadAll(r)
	if err != nil || string(body) != "a\x00bc" {
		t.Fatal(body, err)
	}
	head := encodeRequest(req, "front1:3000", "10.0.0.1", "abc")
	if strings.Contains(head, "secret") || !strings.Contains(head, "X-Keep: ok\r\n") ||
		!strings.Contains(head, "X-Forwarded-For: 10.0.0.1\r\n") || !strings.HasPrefix(head, "POST /echo?q=1 HTTP/1.1\r\n") {
		t.Fatal(head)
	}
}

func TestBadInput(t *testing.T) {
	for _, extra := range []string{"Host: second\r\n", "Content-Length: -1\r\n", "Content-Length: 5\r\nContent-Length: 2\r\n",
		"Transfer-Encoding: chunked\r\n", "Bad Field: value\r\n", "X: a\x00b\r\n", "X: " + strings.Repeat("x", 9000) + "\r\n"} {
		raw := "GET / HTTP/1.1\r\nHost: shop.test\r\n" + extra + "\r\n"
		if _, err := parseRequest(bufio.NewReader(strings.NewReader(raw))); err == nil {
			t.Error("accepted invalid headers")
		}
	}
}

func TestConcurrentPolicies(t *testing.T) {
	p := testProxy(t)
	w := &p.limit
	w.max = 3
	start := w.start
	pool := p.match(request{host: "shop.test", method: "GET", target: "/pool"})
	var wg sync.WaitGroup
	results := make(chan string, 100)
	allowed := make(chan bool, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- pool.next(); allowed <- w.allow("a", start) }()
	}
	wg.Wait()
	close(results)
	close(allowed)
	counts := map[string]int{}
	for target := range results {
		counts[target]++
	}
	if counts["front1:3000"] != 50 || counts["front2:3000"] != 50 {
		t.Fatal(counts)
	}
	n := 0
	for ok := range allowed {
		if ok {
			n++
		}
	}
	if n != 3 || !w.allow("b", start) || w.allow("a", start.Add(w.size-time.Nanosecond)) ||
		!w.allow("a", start.Add(w.size)) {
		t.Fatal("incorrect quota or fixed boundary", n)
	}
}

// Exercise the real relay against a TCP server with a body larger than its buffers.
func TestRelay(t *testing.T) {
	for _, good := range []bool{true, false} {
		p := testProxy(t)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		p.routes[routeKey{"shop.test", "POST", "/echo"}] = &roundRobin{servers: []string{l.Addr().String()}}
		payload := bytes.Repeat([]byte{0, 255, '\r', '\n'}, 65536)
		result := make(chan error, 1)
		go func() {
			c, err := l.Accept()
			if err != nil {
				result <- err
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			r := bufio.NewReader(c)
			req, err := parseRequest(r)
			if err != nil || req.length != int64(len(payload)) {
				result <- fmt.Errorf("upstream request: %v", err)
				return
			}
			data, err := io.ReadAll(io.LimitReader(r, req.length))
			if err != nil || !bytes.Equal(data, payload) {
				result <- fmt.Errorf("upstream body differs")
				return
			}
			if !good {
				_, err = io.WriteString(c, "broken status\r\n\r\n")
				result <- err
				return
			}
			_, err = fmt.Fprintf(c, "HTTP/1.1 201 Created\r\nX-Hop: secret\r\nConnection: x-hop\r\nSet-Cookie: a=1\r\nSet-Cookie: b=2\r\nContent-Length: %d\r\n\r\n", len(data))
			if err == nil {
				_, err = c.Write(data)
			}
			result <- err
		}()
		client, proxySide := net.Pipe()
		client.SetDeadline(time.Now().Add(6 * time.Second))
		go p.handleHTTP(proxySide, "test")
		fmt.Fprintf(client, "POST /echo HTTP/1.1\r\nHost: shop.test\r\nContent-Length: %d\r\n\r\n", len(payload))
		if _, err = client.Write(payload); err != nil {
			t.Fatal(err)
		}
		wire, err := io.ReadAll(client)
		client.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		head, body, ok := bytes.Cut(wire, []byte("\r\n\r\n"))
		if !ok {
			t.Fatal("missing response headers")
		}
		if !good {
			if !bytes.HasPrefix(head, []byte("HTTP/1.1 502 ")) {
				t.Fatal(string(head))
			}
		} else if !bytes.HasPrefix(head, []byte("HTTP/1.1 201 ")) || bytes.Contains(head, []byte("secret")) ||
			bytes.Count(head, []byte("Set-Cookie:")) != 2 || !bytes.Equal(body, payload) {
			t.Fatal(string(head), len(body))
		}
	}
}
