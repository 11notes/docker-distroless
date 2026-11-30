package main

import (
	"context"
	"crypto/tls"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/minio/madmin-go/v3"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	reqs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "minio_trace_requests_total",
		Help: "S3 requests seen in MinIO trace",
	}, []string{"client", "api", "status"})
	restarts = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "minio_trace_restarts_total", Help: "Trace stream (re)connects"})

	mu         sync.Mutex
	seen       = map[string]struct{}{}
	maxClients = 500
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func clientLabel(c string) string {
	if c == "" {
		return "unknown"
	}
	if h, _, err := net.SplitHostPort(c); err == nil {
		c = h
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := seen[c]; ok {
		return c
	}
	if len(seen) < maxClients {
		seen[c] = struct{}{}
		return c
	}
	return "other"
}

func runTrace(ctx context.Context) error {
	adm, err := madmin.NewWithOptions(env("MINIO_ENDPOINT", "minio:9000"), &madmin.Options{
		Creds:  credentials.NewStaticV4(os.Getenv("MINIO_USER"), os.Getenv("MINIO_SECRET"), ""),
		Secure: env("MINIO_TLS", "false") == "true",
	})
	if err != nil {
		return err
	}
	if env("MINIO_INSECURE", "false") == "true" {
		adm.SetCustomTransport(&http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		})
	}

	restarts.Inc()
	for ti := range adm.ServiceTrace(ctx, madmin.ServiceTraceOpts{S3: true}) {
		if ti.Err != nil {
			return ti.Err
		}
		t := ti.Trace
		if t.HTTP == nil {
			continue
		}
		api := strings.TrimPrefix(t.FuncName, "s3.")
		if api == "" {
			api = "unknown"
		}
		status := "0xx"
		if sc := t.HTTP.RespInfo.StatusCode; sc >= 100 {
			status = strconv.Itoa(sc/100) + "xx"
		}
		reqs.WithLabelValues(clientLabel(t.HTTP.ReqInfo.Client), api, status).Inc()
	}
	return ctx.Err()
}

func main() {
	if n, err := strconv.Atoi(os.Getenv("MAX_CLIENTS")); err == nil && n > 0 {
		maxClients = n
	}
	prometheus.MustRegister(reqs, restarts)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	http.Handle("/metrics", promhttp.Handler())
	go func() { log.Fatal(http.ListenAndServe(":9090", nil)) }()

	delay := 5 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		if err := runTrace(ctx); err != nil && ctx.Err() == nil {
			log.Printf("trace ended: %v", err)
		}
		if time.Since(start) > time.Minute {
			delay = 5 * time.Second
		} else if delay < 2*time.Minute {
			delay *= 2
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
}