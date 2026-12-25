package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

type Config struct {
	HTTPListen string `json:"http_listen"`
	SSHListen  string `json:"ssh_listen"`
	SSHTarget  string `json:"ssh_target"`
	LogFile    string `json:"log_file"`
	Rate       struct {
		Requests int `json:"requests"`
		Seconds  int `json:"window_seconds"`
	} `json:"rate_limit"`
	Algorithm string
	Pools     map[string][]string
	Routes    []struct{ Host, Method, Path, Pool string }
}

type routeKey struct{ host, method, path string }
type balancer interface{ next() string }

type roundRobin struct {
	mu      sync.Mutex
	servers []string
	index   int
}

func (r *roundRobin) next() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	server := r.servers[r.index]
	r.index = (r.index + 1) % len(r.servers)
	return server
}

type proxy struct {
	Config
	routes map[routeKey]balancer
	limit  window
}

func loadConfig(path string) (*proxy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &proxy{routes: make(map[routeKey]balancer)}
	if err := json.Unmarshal(data, &p.Config); err != nil {
		return nil, err
	}
	if p.Algorithm != "round_robin" || p.Rate.Requests < 1 || p.Rate.Seconds < 1 ||
		p.Rate.Seconds > 86400 || len(p.Routes) == 0 || p.LogFile == "" {
		return nil, fmt.Errorf("invalid algorithm, rate limit, routes or log file")
	}
	if _, _, err := net.SplitHostPort(p.SSHTarget); err != nil {
		return nil, err
	}
	pools := make(map[string]balancer)
	for name, targets := range p.Pools {
		if len(targets) == 0 {
			return nil, fmt.Errorf("empty pool %q", name)
		}
		for _, addr := range targets {
			if _, _, err := net.SplitHostPort(addr); err != nil {
				return nil, err
			}
		}
		pools[name] = &roundRobin{servers: targets}
	}
	for _, r := range p.Routes {
		key := routeKey{strings.ToLower(r.Host), r.Method, r.Path}
		if r.Host == "" || r.Method == "" || !strings.HasPrefix(r.Path, "/") ||
			pools[r.Pool] == nil || p.routes[key] != nil {
			return nil, fmt.Errorf("invalid or duplicate route %+v", r)
		}
		p.routes[key] = pools[r.Pool]
	}
	p.limit = window{start: time.Now(), size: time.Duration(p.Rate.Seconds) * time.Second,
		max: p.Rate.Requests, counts: make(map[string]int)}
	return p, nil
}

func (p *proxy) match(req request) balancer {
	host := req.host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	path, _, _ := strings.Cut(req.target, "?")
	return p.routes[routeKey{strings.ToLower(host), req.method, path}]
}

// All IPs share the same fixed boundaries, anchored at proxy startup.
type window struct {
	mu     sync.Mutex
	start  time.Time
	size   time.Duration
	max    int
	counts map[string]int
}

func (w *window) allow(ip string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if elapsed := now.Sub(w.start); elapsed >= w.size {
		w.start = w.start.Add(elapsed / w.size * w.size)
		clear(w.counts)
	}
	if w.counts[ip] >= w.max {
		return false
	}
	w.counts[ip]++
	return true
}
