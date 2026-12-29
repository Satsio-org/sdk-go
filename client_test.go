package satsio

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	testKey    = "test-key"
	testSecret = "test-secret"
)

// Vectors made with: printf '%s' "$msg" | openssl dgst -sha256 -hmac test-secret
func TestSign(t *testing.T) {
	tests := []struct {
		method, uri, body, want string
	}{
		{"GET", "/api/v1/ext/orders/open?symbol=BTC_USDT", "",
			"85d0d11319804b669e4616bc1ae1df1c4ef17332c8c5f91ad80807d16d1e84dd"},
		{"POST", "/api/v1/ext/orders", `{"amount":"1"}`,
			"9c6a349c71a8cc548a454faa1ed59259c75319ae321b9911ea7ce1a88b94779a"},
	}
	for _, tt := range tests {
		if got := Sign(testSecret, "1700000000000", tt.method, tt.uri, []byte(tt.body)); got != tt.want {
			t.Errorf("Sign(%s %s) = %s, want %s", tt.method, tt.uri, got, tt.want)
		}
	}
}

// verify checks a request the way backend middleware/apikey.go does:
// HMAC over X-TIMESTAMP + method + original URL + body.
func verify(r *http.Request, body []byte) bool {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(r.Header.Get("X-TIMESTAMP") + r.Method + r.RequestURI))
	mac.Write(body)
	sig, err := hex.DecodeString(r.Header.Get("X-SIGNATURE"))
	return err == nil && r.Header.Get("X-API-KEY") == testKey && hmac.Equal(sig, mac.Sum(nil))
}

func newTestClient(t *testing.T, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/api/v1", append([]Option{WithAPIKey(testKey, testSecret)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDoSignedRequestPassesServerCheck(t *testing.T) {
	var gotPath, gotQuery, gotBody, gotWindow string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !verify(r, body) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error_code":3202,"message":"bad signature"}`))
			return
		}
		gotPath, gotQuery, gotBody = r.URL.Path, r.URL.RawQuery, string(body)
		gotWindow = r.Header.Get("X-RECV-WINDOW")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, WithRecvWindow(10*time.Second))

	var out struct{ OK bool }
	// A query value that needs escaping, so the signed URI must match the sent one.
	q := url.Values{"symbol": {"BTC_USDT"}, "note": {"a b&c"}}
	err := c.do(context.Background(), http.MethodPost, "/orders", q, map[string]string{"amount": "1"}, true, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || gotPath != "/api/v1/ext/orders" || gotQuery != q.Encode() || gotBody != `{"amount":"1"}` || gotWindow != "10000" {
		t.Errorf("got ok=%v path=%q query=%q body=%q window=%q", out.OK, gotPath, gotQuery, gotBody, gotWindow)
	}
}

func TestDoUnsignedSendsNoKeyHeaders(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "" || r.Header.Get("X-SIGNATURE") != "" {
			t.Error("public call sent API key headers")
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := c.do(context.Background(), http.MethodGet, "/markets", nil, nil, false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSignedCallWithoutKey(t *testing.T) {
	c, err := New("http://127.0.0.1:1") // nothing listens; must fail before sending
	if err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), http.MethodGet, "/account/balances", nil, nil, true, nil); !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("err = %v, want ErrNoAPIKey", err)
	}
}

func TestAPIErrors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		retryAfter  string
		body        string
		want        APIError
		rateLimited bool
		duplicate   bool
	}{
		{"api error", 401, "", `{"error_code":3202,"message":"bad signature","request_id":"r1"}`,
			APIError{StatusCode: 401, Code: 3202, Message: "bad signature", RequestID: "r1"}, false, false},
		{"duplicate withdraw", 409, "", `{"error_code":5006,"message":"dup"}`,
			APIError{StatusCode: 409, Code: 5006, Message: "dup"}, false, true},
		{"rate limited", 429, "7", `{"error_code":1003,"message":"slow down"}`,
			APIError{StatusCode: 429, Code: CodeTooManyRequests, Message: "slow down", RetryAfter: 7 * time.Second}, true, false},
		{"non-json body", 502, "", "Bad Gateway\n",
			APIError{StatusCode: 502, Message: "Bad Gateway"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, true, nil)
			var got *APIError
			if !errors.As(err, &got) || !reflect.DeepEqual(*got, tt.want) {
				t.Fatalf("err = %#v, want %#v", err, tt.want)
			}
			if IsRateLimited(err) != tt.rateLimited || IsDuplicateWithdraw(err) != tt.duplicate {
				t.Errorf("IsRateLimited=%v IsDuplicateWithdraw=%v", IsRateLimited(err), IsDuplicateWithdraw(err))
			}
		})
	}
}

func TestSyncTimeShiftsTimestamp(t *testing.T) {
	const skew = 90 * time.Second // server is ahead of us
	var lastTS int64
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/ext/time" {
			_, _ = w.Write([]byte(`{"server_time":` + strconv.FormatInt(time.Now().Add(skew).UnixMilli(), 10) + `}`))
			return
		}
		lastTS, _ = strconv.ParseInt(r.Header.Get("X-TIMESTAMP"), 10, 64)
		_, _ = w.Write([]byte(`{}`))
	})
	ctx := context.Background()
	if err := c.SyncTime(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.do(ctx, http.MethodGet, "/account/balances", nil, nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if diff := time.Duration(lastTS-time.Now().Add(skew).UnixMilli()) * time.Millisecond; diff < -time.Second || diff > time.Second {
		t.Errorf("signed timestamp is %s off the server clock", diff)
	}
}

func TestNewValidates(t *testing.T) {
	bad := []struct {
		url  string
		opts []Option
	}{
		{"api.satsio.com/api/v1", nil},
		{"ftp://api.satsio.com/api/v1", nil},
		{"https://api.satsio.com/api/v1", []Option{WithRecvWindow(61 * time.Second)}},
		{"https://api.satsio.com/api/v1", []Option{WithAPIKey("k", "")}},
	}
	for _, b := range bad {
		if _, err := New(b.url, b.opts...); err == nil {
			t.Errorf("New(%q) accepted bad input", b.url)
		}
	}
	if _, err := New("https://api.satsio.com/api/v1/", WithAPIKey("k", "s"), WithRecvWindow(time.Minute)); err != nil {
		t.Errorf("New rejected good input: %v", err)
	}
}

func TestWithHeader(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Cookie") != "session=tok" || r.Header.Get("X-Extra") != "1" {
			t.Errorf("extra headers missing: %v", r.Header)
		}
		if !verify(r, body) { // a WithHeader("X-SIGNATURE", ...) must not win
			t.Error("signature header was replaced")
		}
		_, _ = w.Write([]byte(`{}`))
	}, WithHeader("Cookie", "session=tok"), WithHeader("X-Extra", "1"), WithHeader("X-SIGNATURE", "bad"))
	if err := c.do(context.Background(), http.MethodGet, "/account/balances", nil, nil, true, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSignedRequestIsNotRedirected(t *testing.T) {
	var hits []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		if r.URL.Path == "/api/v1/ext/time" {
			http.Redirect(w, r, "/api/v1/ext/time2", http.StatusFound)
			return
		}
		if r.URL.Path == "/api/v1/ext/time2" {
			_, _ = w.Write([]byte(`{"server_time":1}`))
			return
		}
		http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusFound)
	})
	_, err := c.Balances(context.Background())
	if err == nil || err.Error() != "satsio: GET /ext/account/balances: unexpected redirect (HTTP 302) to 127.0.0.1:1" {
		t.Errorf("signed call: err = %v", err)
	}
	// A public call still follows redirects.
	if _, err := c.ServerTime(context.Background()); err != nil {
		t.Errorf("public call: %v", err)
	}
	if want := []string{"/api/v1/ext/account/balances", "/api/v1/ext/time", "/api/v1/ext/time2"}; !reflect.DeepEqual(hits, want) {
		t.Errorf("requests = %v, want %v", hits, want)
	}
}

func TestHTMLReplyError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!DOCTYPE html><html>Sign in</html>"))
	})
	_, err := c.ServerTime(context.Background())
	if err == nil || !strings.Contains(err.Error(), "got an HTML page") {
		t.Errorf("err = %v", err)
	}
}
