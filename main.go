package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	listen := flag.String("listen", env("SHIM_LISTEN", ":8190"), "address to listen on")
	targetRaw := flag.String("target", env("COMFYUI_TARGET", "http://127.0.0.1:8188"), "direct ComfyUI base URL")
	warmupRaw := flag.String("warmup", env("LLAMASWAP_WARMUP_URL", "http://127.0.0.1:8080/upstream/comfyui/system_stats"), "llama-swap URL that selects ComfyUI")
	warmupTimeout := flag.Duration("warmup-timeout", envDuration("WARMUP_TIMEOUT", 300*time.Second), "timeout for the llama-swap warmup request")
	flag.Parse()

	target, err := url.Parse(*targetRaw)
	if err != nil {
		log.Fatalf("invalid target URL %q: %v", *targetRaw, err)
	}
	warmupURL, err := url.Parse(*warmupRaw)
	if err != nil {
		log.Fatalf("invalid warmup URL %q: %v", *warmupRaw, err)
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("proxy error method=%s path=%s err=%v", r.Method, r.URL.RequestURI(), err)
		http.Error(w, "comfyui proxy error", http.StatusBadGateway)
	}

	client := &http.Client{Timeout: *warmupTimeout}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK\n"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if err := warmup(r.Context(), client, warmupURL.String()); err != nil {
			log.Printf("warmup failed method=%s path=%s err=%v", r.Method, r.URL.RequestURI(), err)
			http.Error(w, "llama-swap ComfyUI warmup failed", http.StatusBadGateway)
			return
		}

		proxy.ServeHTTP(w, r)
	})

	log.Printf("listening on %s; warming via %s; proxying to %s", *listen, warmupURL, target)
	server := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 30 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}

func warmup(parent context.Context, client *http.Client, warmupURL string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, warmupURL, nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &statusError{status: resp.Status}
	}
	return nil
}

type statusError struct {
	status string
}

func (e *statusError) Error() string {
	return "non-2xx warmup response: " + e.status
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		log.Printf("invalid %s=%q, using %s", key, value, fallback)
		return fallback
	}
	return duration
}
