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
	}, []string{"client", "api", "status", "bucket"})

	rxBytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "minio_trace_rx_bytes_total",
		Help: "Request bytes received by MinIO (client uploads)",
	}, []string{"client", "bucket"})

	txBytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "minio_trace_tx_bytes_total",
		Help: "Response bytes sent by MinIO (client downloads)",
	}, []string{"client", "bucket"})

	duration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "minio_trace_duration_seconds",
		Help: "S3 call duration by API",
		Buckets: prometheus.ExponentialBuckets(0.001, 4, 8), // 1ms .. ~16s
	}, []string{"api"})

	restarts = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "minio_trace_restarts_total", Help: "Trace stream (re)connects"})

	mu sync.Mutex
	seenClients = map[string]struct{}{}
	seenBuckets = map[string]struct{}{}
	maxClients = 500
	maxBuckets = 200
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return d
}

func capped(set map[string]struct{}, limit int, v string) string {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := set[v]; ok {
		return v
	}
	if len(set) < limit {
		set[v] = struct{}{}
		return v
	}
	return "other"
}

func clientLabel(c string) string {
	if c == "" {
		return "unknown"
	}
	if h, _, err := net.SplitHostPort(c); err == nil {
		c = h
	}
	return capped(seenClients, maxClients, c)
}

func bucketLabel(path string) string {
	b := strings.TrimPrefix(path, "/")
	if i := strings.IndexByte(b, '/'); i >= 0 {
		b = b[:i]
	}
	if b == "" {
		return "-"
	}
	return capped(seenBuckets, maxBuckets, b)
}

func runTrace(ctx context.Context) error {
	adm, err := madmin.NewWithOptions(env("MINIO_ENDPOINT", "minio:9000"), &madmin.Options{
		Creds: credentials.NewStaticV4(os.Getenv("MINIO_USER"), os.Getenv("MINIO_SECRET"), ""),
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

		path := t.Path
		if path == "" {
			path = t.HTTP.ReqInfo.Path
		}

		client := clientLabel(t.HTTP.ReqInfo.Client)
		bucket := bucketLabel(path)

		reqs.WithLabelValues(client, api, status, bucket).Inc()

		if n := t.HTTP.CallStats.InputBytes; n > 0 {
			rxBytes.WithLabelValues(client, bucket).Add(float64(n))
		}
		if n := t.HTTP.CallStats.OutputBytes; n > 0 {
			txBytes.WithLabelValues(client, bucket).Add(float64(n))
		}

		d := t.Duration
		if d == 0 {
			d = t.HTTP.CallStats.Latency
		}
		duration.WithLabelValues(api).Observe(d.Seconds())
	}
	return ctx.Err()
}

func main() {
	maxClients = envInt("MAX_CLIENTS", maxClients)
	maxBuckets = envInt("MAX_BUCKETS", maxBuckets)
	prometheus.MustRegister(reqs, rxBytes, txBytes, duration, restarts)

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