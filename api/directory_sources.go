package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/oauth2"
)

const (
	maxTokenBytes       = 1 << 20
	maxPageBytes        = 16 << 20
	maxSourceBytes      = 256 << 20
	maxAccountBytes     = 64 << 10
	maxAccountAliases   = 1024
	maxSourceAccounts   = 100_000
	maxSourcePages      = 2000
	maxProviderAttempts = 3
	providerTimeout     = 20 * time.Second
	maxRetryDelay       = time.Minute
)

type directorySnapshot struct {
	GoogleCustomerID string
	EntraTenantID    string
	Google           map[string]googleRecord
	Entra            map[string]entraRecord
}

func readSnapshot(ctx context.Context, sources directorySources) (directorySnapshot, error) {
	if !sources.configured() {
		return directorySnapshot{}, directoryConfiguration
	}
	workspace, err := readSource(ctx, sources.transport, sources.workspaceReader(), maxSourceBytes)
	if err != nil {
		return directorySnapshot{}, err
	}
	entra, err := readSource(ctx, sources.transport, sources.entraReader(), maxSourceBytes)
	if err != nil {
		return directorySnapshot{}, err
	}
	return directorySnapshot{sources.googleCustomerID, sources.entraTenantID, workspace, entra}, nil
}

type directoryReader[T any] struct {
	provider directoryFailure
	tokens   func(context.Context) oauth2.TokenSource
	firstURL string
	page     func([]byte) (json.RawMessage, string, error)
	row      func(json.RawMessage) (string, T, error)
}

func directoryText(value string) bool {
	return strings.TrimSpace(value) != "" && !strings.ContainsRune(value, 0)
}

func directoryName(name, fallback string) string {
	if strings.TrimSpace(name) == "" {
		return fallback
	}
	return name
}

type tokenTransport func(*http.Request) (*http.Response, error)

func (send tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) { return send(req) }

func readSource[T any](ctx context.Context, transport http.RoundTripper, reader directoryReader[T], remaining int) (map[string]T, error) {
	var tokenErr error
	client := &http.Client{Transport: tokenTransport(func(req *http.Request) (*http.Response, error) {
		resp, data, err := providerRequest(ctx, transport, req, reader.provider, maxTokenBytes)
		if err != nil {
			tokenErr = err
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(data))
		return resp, nil
	})}
	tokens := reader.tokens(context.WithValue(ctx, oauth2.HTTPClient, client))
	records := make(map[string]T)
	visited := make(map[string]bool)
	for next := reader.firstURL; next != ""; {
		if visited[next] {
			return nil, invalidDirectoryData
		}
		if len(visited) >= maxSourcePages || remaining <= 0 {
			return nil, directoryLimit
		}
		visited[next] = true
		token, err := tokens.Token()
		if tokenErr != nil {
			return nil, tokenErr
		}
		if err != nil || !token.Valid() || !strings.EqualFold(token.Type(), "Bearer") {
			return nil, reader.provider
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, invalidDirectoryData
		}
		token.SetAuthHeader(req)
		_, data, err := providerRequest(ctx, transport, req, reader.provider, min(remaining, maxPageBytes))
		if err != nil {
			return nil, err
		}
		remaining -= len(data)
		if !utf8.Valid(data) {
			return nil, invalidDirectoryData
		}
		rows, cursor, err := reader.page(data)
		if err != nil {
			return nil, err
		}
		if err := reader.addRows(ctx, records, rows); err != nil {
			return nil, err
		}
		next = cursor
	}
	if len(records) == 0 {
		return nil, invalidDirectoryData
	}
	return records, nil
}

func (r directoryReader[T]) addRows(ctx context.Context, records map[string]T, rows json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(rows))
	if start, _ := decoder.Token(); start != json.Delim('[') {
		return invalidDirectoryData
	}
	for decoder.More() {
		if err := directoryContextError(ctx); err != nil {
			return err
		}
		var raw json.RawMessage
		if decoder.Decode(&raw) != nil {
			return invalidDirectoryData
		}
		if len(raw) > maxAccountBytes {
			return directoryLimit
		}
		id, record, err := r.row(raw)
		if err != nil {
			return err
		}
		if previous, found := records[id]; found && !reflect.DeepEqual(previous, record) {
			return invalidDirectoryData
		}
		records[id] = record
		if len(records) > maxSourceAccounts {
			return directoryLimit
		}
	}
	return nil
}

func providerRequest(ctx context.Context, transport http.RoundTripper, req *http.Request, provider directoryFailure, limit int) (*http.Response, []byte, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	for attempt := 1; ; attempt++ {
		if err := directoryContextError(ctx); err != nil {
			return nil, nil, err
		}
		resp, data, err := providerAttempt(ctx, transport, req, limit)
		if err := directoryContextError(ctx); err != nil {
			return nil, nil, err
		}
		if err == directoryLimit {
			return nil, nil, err
		}
		if err == nil && resp.StatusCode == http.StatusOK {
			return resp, data, nil
		}
		if attempt == maxProviderAttempts || !retryProvider(resp, err) {
			return nil, nil, provider
		}
		delay := providerDelay(resp, attempt)
		if delay > maxRetryDelay {
			return nil, nil, provider
		}
		if deadline, ok := ctx.Deadline(); ok && delay >= time.Until(deadline) {
			return nil, nil, directoryTimeout
		}
		select {
		case <-ctx.Done():
			return nil, nil, directoryContextError(ctx)
		case <-time.After(delay):
		}
	}
}

func providerAttempt(ctx context.Context, transport http.RoundTripper, req *http.Request, limit int) (*http.Response, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	attempt := req.Clone(ctx)
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, nil, err
		}
		attempt.Body = body
	}
	resp, err := transport.RoundTrip(attempt)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return resp, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if len(data) > limit {
		return resp, nil, directoryLimit
	}
	return resp, data, err
}

func retryProvider(resp *http.Response, err error) bool {
	if resp != nil && resp.StatusCode != http.StatusOK {
		return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 && resp.StatusCode < 600
	}
	network, ok := errors.AsType[net.Error](err)
	return ok && (network.Timeout() || network.Temporary()) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE)
}

func providerDelay(resp *http.Response, attempt int) time.Duration {
	fallback := time.Duration(attempt) * time.Second
	if resp == nil {
		return fallback
	}
	value := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if when, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(when))
	}
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return fallback
	}
	seconds, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return maxRetryDelay + time.Second
	}
	return time.Duration(seconds) * time.Second
}
