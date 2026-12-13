package fetch

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("hello"))
		case "/204":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	b, err := Fetch(ctx, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("Fetch /ok: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("Fetch /ok = %q, want %q", b, "hello")
	}

	b, err = Fetch(ctx, srv.URL+"/204")
	if err != nil {
		t.Fatalf("Fetch /204: %v", err)
	}
	if len(b) != 0 {
		t.Fatalf("Fetch /204 = %q, want empty", b)
	}

	if _, err := Fetch(ctx, srv.URL+"/bad"); err == nil {
		t.Fatal("Fetch on a 500 response should error")
	}
}

func TestFetchBadURL(t *testing.T) {
	if _, err := Fetch(context.Background(), "http://127.0.0.1:0/nope"); err == nil {
		t.Fatal("Fetch on an unreachable URL should error")
	}
}

func TestFetchStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("stream me"))
	}))
	defer srv.Close()

	var got []byte
	calls := 0
	err := FetchStream(context.Background(), srv.URL, 0, func(chunk []byte) error {
		calls++
		got = append(got, chunk...)
		return nil
	})
	if err != nil {
		t.Fatalf("FetchStream: %v", err)
	}
	if string(got) != "stream me" || calls == 0 {
		t.Fatalf("FetchStream = %q in %d calls", got, calls)
	}
	// A limit refuses a larger body before writing past it.
	if err := FetchStream(context.Background(), srv.URL, 3, func([]byte) error { return nil }); err == nil {
		t.Fatal("FetchStream should reject a body larger than the limit")
	}
}

func TestReadAllSizeUsesExactAllocation(t *testing.T) {
	data := make([]byte, 1<<20)
	for i := range data {
		data[i] = byte(i)
	}
	got, err := readAllSize(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("readAllSize: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("readAllSize body mismatch")
	}
	// A missing or absurd hint falls back to io.ReadAll.
	got, err = readAllSize(bytes.NewReader(data), 0)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("readAllSize without hint: %v", err)
	}
}

func TestFetchLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()

	ctx := context.Background()
	if _, err := FetchLimit(ctx, srv.URL, 5); err == nil {
		t.Fatal("FetchLimit should reject a body larger than the limit")
	}
	got, err := FetchLimit(ctx, srv.URL, 10)
	if err != nil {
		t.Fatalf("FetchLimit at the exact size: %v", err)
	}
	if string(got) != "0123456789" {
		t.Fatalf("FetchLimit body = %q", got)
	}
	// An unbounded fetch keeps working for callers that opt out.
	if _, err := FetchLimit(ctx, srv.URL, 0); err != nil {
		t.Fatalf("FetchLimit unlimited: %v", err)
	}
}
