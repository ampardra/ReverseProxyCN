package main

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The reader stays attached to its socket. It may already hold part of the body.
type field struct{ name, value string }
type headers struct {
	fields []field
	length int64 // -1 when Content-Length was absent
}

type request struct {
	method, target, host string
	headers
}

type response struct {
	status string
	code   int
	headers
}

var invalid = errors.New("invalid or unsupported HTTP message")

func token(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

func line(r *bufio.Reader) (string, error) {
	b, err := r.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	if len(b) < 2 || b[len(b)-2] != '\r' {
		return "", invalid
	}
	for _, c := range b[:len(b)-2] {
		if (c < 32 && c != '\t') || c == 127 {
			return "", invalid
		}
	}
	return string(b[:len(b)-2]), nil
}

func readHeaders(r *bufio.Reader) (headers, error) {
	h := headers{length: -1}
	for size := 0; size < 32*1024; {
		s, err := line(r)
		if err != nil {
			return h, err
		}
		size += len(s) + 2
		if s == "" {
			return h, nil
		}
		name, value, ok := strings.Cut(s, ":")
		if !ok || !token(name) {
			return h, invalid
		}
		value = strings.Trim(value, " \t")
		switch strings.ToLower(name) {
		case "content-length":
			if h.length >= 0 || value == "" || strings.Trim(value, "0123456789") != "" {
				return h, invalid
			}
			h.length, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return h, invalid
			}
		case "transfer-encoding":
			// Phase 1 uses explicit lengths. Never reinterpret an unsupported coding.
			return h, invalid
		case "connection":
			for _, opt := range strings.Split(value, ",") {
				if !token(strings.Trim(opt, " \t")) {
					return h, invalid
				}
			}
		}
		h.fields = append(h.fields, field{name, value})
	}
	return h, invalid
}

func parseRequest(r *bufio.Reader) (request, error) {
	var req request
	s, err := line(r)
	if err != nil {
		return req, err
	}
	parts := strings.Split(s, " ")
	if len(parts) != 3 || !token(parts[0]) || !strings.HasPrefix(parts[1], "/") ||
		strings.ContainsAny(parts[1], "\t#") || parts[2] != "HTTP/1.1" {
		return req, invalid
	}
	req.method, req.target = parts[0], parts[1]
	req.headers, err = readHeaders(r)
	if err != nil {
		return req, err
	}
	for _, f := range req.fields {
		if strings.EqualFold(f.name, "Host") {
			if req.host != "" || f.value == "" || strings.ContainsAny(f.value, " \t,/@") {
				return req, invalid
			}
			req.host = f.value
		}
	}
	if req.host == "" {
		return req, invalid
	}
	return req, nil
}

func parseResponse(r *bufio.Reader) (response, error) {
	var res response
	s, err := line(r)
	if err != nil {
		return res, err
	}
	parts := strings.SplitN(s, " ", 3)
	if len(parts) != 3 || (parts[0] != "HTTP/1.1" && parts[0] != "HTTP/1.0") || len(parts[1]) != 3 {
		return res, invalid
	}
	res.code, err = strconv.Atoi(parts[1])
	if err != nil || res.code < 200 || res.code > 599 {
		return res, invalid
	}
	res.status = s
	res.headers, err = readHeaders(r)
	return res, err
}

// RFC 9110 §7.6.1 applies in both directions. Collect ALL options before
// copying fields, even if a named field appeared earlier than Connection.
func (h headers) writeEndToEnd(b *strings.Builder, replace ...string) {
	drop := map[string]bool{"connection": true, "proxy-connection": true, "keep-alive": true,
		"te": true, "trailer": true, "transfer-encoding": true, "upgrade": true,
		"proxy-authorization": true, "proxy-authenticate": true, "content-length": true, "x-request-id": true}
	for _, name := range replace {
		drop[name] = true
	}
	for _, f := range h.fields {
		if strings.EqualFold(f.name, "Connection") {
			for _, option := range strings.Split(f.value, ",") {
				drop[strings.ToLower(strings.Trim(option, " \t"))] = true
			}
		}
	}
	for _, f := range h.fields {
		if !drop[strings.ToLower(f.name)] {
			fmt.Fprintf(b, "%s: %s\r\n", f.name, f.value)
		}
	}
	if h.length >= 0 {
		fmt.Fprintf(b, "Content-Length: %d\r\n", h.length)
	}
}

func encodeRequest(req request, target, ip, id string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", req.method, req.target)
	req.writeEndToEnd(&b, "host", "x-forwarded-for", "x-forwarded-host", "expect")
	fmt.Fprintf(&b, "Host: %s\r\nX-Forwarded-Host: %s\r\nX-Forwarded-For: %s\r\n", target, req.host, ip)
	fmt.Fprintf(&b, "X-Request-ID: %s\r\nConnection: close\r\n\r\n", id)
	return b.String()
}

func encodeResponse(res response, id string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\r\n", res.status)
	res.writeEndToEnd(&b)
	fmt.Fprintf(&b, "X-Request-ID: %s\r\nConnection: close\r\n\r\n", id)
	return b.String()
}
