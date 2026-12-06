package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// verifier takes an extracted value and returns a status text.
type verifier func(value string) string

// unverified is the status for extractors that only list matches.
const unverified = "unverified"

// httpConfig is the "verifiers.http" section of rules.json.
type httpConfig struct {
	TimeoutSeconds int    `json:"timeoutSeconds"`
	UserAgent      string `json:"userAgent"`
	Statuses       struct {
		ByClass map[string]string `json:"byClass"`
		ByCode  map[string]string `json:"byCode"`
		Default string            `json:"default"`
	} `json:"statuses"`
	Errors struct {
		Timeout    string `json:"timeout"`
		NoResponse string `json:"noResponse"`
		Invalid    string `json:"invalid"`
	} `json:"errors"`
}

// build resolves a verifier name to a function, using its section of rules.json.
// To add a verifier: add a case here and a section in the JSON.
func build(name string, raw json.RawMessage) (verifier, error) {
	switch name {
	case "":
		return func(string) string { return unverified }, nil
	case "http":
		if raw == nil {
			return nil, errors.New(`missing section "verifiers.http"`)
		}
		var c httpConfig
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("verifiers.http: %w", err)
		}
		return httpVerifier(c), nil
	}
	return nil, fmt.Errorf("unknown verifier %q", name)
}

// httpVerifier sends a GET without following redirects and classifies the response with the config tables.
func httpVerifier(c httpConfig) verifier {
	client := &http.Client{
		Timeout: time.Duration(cmp.Or(c.TimeoutSeconds, 8)) * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(value string) string {
		req, err := http.NewRequest(http.MethodGet, value, nil)
		if err != nil {
			return c.Errors.Invalid
		}
		req.Header.Set("User-Agent", c.UserAgent)
		resp, err := client.Do(req)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return c.Errors.Timeout
			}
			return c.Errors.NoResponse
		}
		defer resp.Body.Close()
		// Discard part of the body so the connection can be reused for the next value.
		_, _ = io.CopyN(io.Discard, resp.Body, 4096)
		code := strconv.Itoa(resp.StatusCode)
		return cmp.Or(c.Statuses.ByCode[code], c.Statuses.ByClass[code[:1]], c.Statuses.Default)
	}
}

// verifyAll runs each verifier once per (extractor, value), with a fixed pool of workers.
func verifyAll(cfg *Config, findings []Finding) map[string]string {
	pending := make(map[string]Finding, len(findings))
	for _, f := range findings {
		pending[f.Key()] = f
	}

	results := make(map[string]string, len(pending))

	type job struct {
		key string
		f   Finding
	}
	jobs := make(chan job)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for range min(cfg.Concurrency, len(pending)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				status := j.f.check(j.f.Value)
				mu.Lock()
				results[j.key] = status
				mu.Unlock()
			}
		}()
	}

	for key, f := range pending {
		jobs <- job{key, f}
	}
	close(jobs)
	wg.Wait()
	return results
}
