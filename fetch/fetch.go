package fetch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

// Fetch performs a GET and returns the response body. It is unbounded; callers
// that handle untrusted or user-supplied URLs should use FetchLimit.
func Fetch(ctx context.Context, url string) ([]byte, error) {
	return FetchLimit(ctx, url, 0)
}

// FetchLimit performs a GET and returns at most maxBytes of the response body.
// A body larger than maxBytes is rejected, and the check happens while reading
// so an oversized response is never fully materialized. maxBytes <= 0 keeps the
// unbounded behavior.
func FetchLimit(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 204 {
		return nil, fmt.Errorf("fetch failed: %d", resp.StatusCode)
	}
	if maxBytes > 0 && resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("fetch: body is %d bytes, limit %d", resp.ContentLength, maxBytes)
	}
	body := io.Reader(resp.Body)
	if maxBytes > 0 {
		body = io.LimitReader(resp.Body, maxBytes+1)
	}
	data, err := readAllSize(body, resp.ContentLength)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("fetch: body exceeds %d bytes", maxBytes)
	}
	return data, nil
}

// fetchSizeHintMax caps how much a Content-Length hint may preallocate. A
// hostile or wrong hint must not make the caller reserve a huge buffer.
const fetchSizeHintMax = 64 << 20

// readAllSize reads body, preallocating one buffer when the response declared a
// plausible length. io.ReadAll's doubling growth copies a multi-MiB body
// several times, which raises the Web worker's wasm high-water mark (it never
// shrinks); an exact-size read allocates once.
func readAllSize(body io.Reader, size int64) ([]byte, error) {
	if size <= 0 || size > fetchSizeHintMax {
		return io.ReadAll(body)
	}
	var buf bytes.Buffer
	buf.Grow(int(size))
	if _, err := buf.ReadFrom(body); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FetchStream performs a GET and calls write for each chunk of the response
// body, stopping at maxBytes. Unlike Fetch/FetchLimit it never materializes the
// body, so a caller can forward a large download to a sink (for example a Web
// Blob) with a fixed-size Go buffer.
func FetchStream(ctx context.Context, url string, maxBytes int64, write func([]byte) error) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 204 {
		return fmt.Errorf("fetch failed: %d", resp.StatusCode)
	}
	if maxBytes > 0 && resp.ContentLength > maxBytes {
		return fmt.Errorf("fetch: body is %d bytes, limit %d", resp.ContentLength, maxBytes)
	}
	buf := make([]byte, 64<<10)
	var total int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			total += int64(n)
			if maxBytes > 0 && total > maxBytes {
				return fmt.Errorf("fetch: body exceeds %d bytes", maxBytes)
			}
			if err := write(buf[:n]); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// maxPutResponseBytes bounds the response body an upload reads back. Blossom
// answers with a small descriptor; a hostile or misconfigured server must not
// be able to stream an unbounded body into the worker.
const maxPutResponseBytes = 1 << 20

// Put sends a PUT request with a binary body and returns the response body. It
// is the upload counterpart to Fetch (a Blossom PUT /upload on every platform).
// headers are added verbatim (for example the Blossom `Authorization` token).
func Put(ctx context.Context, url, contentType string, body []byte, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		reason, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("put failed: %d %s", resp.StatusCode, string(reason))
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxPutResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxPutResponseBytes {
		return nil, fmt.Errorf("put: response exceeds %d bytes", maxPutResponseBytes)
	}
	return out, nil
}
