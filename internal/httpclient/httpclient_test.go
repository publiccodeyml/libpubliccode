package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	netutil "github.com/publiccodeyml/libpubliccode/v5/internal"
)

type step struct {
	status     int
	retryAfter string
	rateReset  string
	remaining  string
}

// newClient starts a server that answers the steps in order and then 200
// with a body. The client records each wait instead of sleeping.
func newClient(t *testing.T, steps ...step) (*Client, string, *[]time.Duration) {
	t.Helper()

	var waits []time.Duration
	calls := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls < len(steps) {
			s := steps[calls]
			calls++
			if s.retryAfter != "" {
				w.Header().Set("Retry-After", s.retryAfter)
			}
			if s.rateReset != "" {
				w.Header().Set("X-Ratelimit-Reset", s.rateReset)
			}
			if s.remaining != "" {
				w.Header().Set("X-Ratelimit-Remaining", s.remaining)
			}
			w.WriteHeader(s.status)

			return
		}
		_, _ = w.Write([]byte("body"))
	}))
	t.Cleanup(srv.Close)

	c := New(srv.Client())
	c.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)

		return nil
	}
	c.now = func() time.Time { return time.Unix(1000, 0) }

	return c, srv.URL + "/file.txt", &waits
}

func TestGetReturnsTheBody(t *testing.T) {
	c, url, waits := newClient(t)

	body, err := c.Get(url, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(body) != "body" {
		t.Errorf("body = %q, want %q", body, "body")
	}
	if len(*waits) != 0 {
		t.Errorf("waited %v, want no wait", *waits)
	}
}

func TestGetSendsTheHeaders(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
	}))
	t.Cleanup(srv.Close)

	_, err := New(srv.Client()).Get(srv.URL, map[string]string{"Authorization": "token x"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "token x" {
		t.Errorf("Authorization = %q, want %q", got, "token x")
	}
}

func TestGetNotFound(t *testing.T) {
	c, url, _ := newClient(t, step{status: http.StatusNotFound})

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if err.Error() != "not found" {
		t.Errorf("err = %q, want %q", err, "not found")
	}
}

func TestGetForbiddenIsNotRetried(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusForbidden})

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if len(*waits) != 0 {
		t.Errorf("waited %v, want no wait", *waits)
	}
}

func TestGetForbiddenWithRetryAfterIsRetried(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusForbidden, retryAfter: "2"})

	body, err := c.Get(url, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(body) != "body" {
		t.Errorf("body = %q, want %q", body, "body")
	}
	if want := []time.Duration{2 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetHonorsRetryAfterOnRateLimit(t *testing.T) {
	c, url, waits := newClient(t,
		step{status: http.StatusTooManyRequests, retryAfter: "3"},
		step{status: http.StatusTooManyRequests, retryAfter: "5"},
	)

	body, err := c.Get(url, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(body) != "body" {
		t.Errorf("body = %q, want %q", body, "body")
	}
	if want := []time.Duration{3 * time.Second, 5 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetBacksOffWithoutRetryAfter(t *testing.T) {
	c, url, waits := newClient(t,
		step{status: http.StatusTooManyRequests},
		step{status: http.StatusTooManyRequests, retryAfter: "garbage"},
		step{status: http.StatusTooManyRequests},
	)

	_, err := c.Get(url, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetGivesUpAfterMaxAttempts(t *testing.T) {
	steps := make([]step, maxAttempts+1)
	for i := range steps {
		steps[i] = step{status: http.StatusTooManyRequests, retryAfter: "1"}
	}
	c, url, waits := newClient(t, steps...)

	_, err := c.Get(url, nil)
	if err == nil {
		t.Fatal("expected an error after the last attempt")
	}
	if len(*waits) != maxAttempts-1 {
		t.Errorf("waited %d times, want %d", len(*waits), maxAttempts-1)
	}
}

func TestGetServerErrorIsNotRetried(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusInternalServerError})

	_, err := c.Get(url, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(*waits) != 0 {
		t.Errorf("waited %v, want no wait", *waits)
	}
}

func TestGetTransportError(t *testing.T) {
	_, err := New(&http.Client{}).Get("http://localhost:1/", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
}

// A body that fails after some data is how the size cap of the safe
// client reaches Get when the server sends no Content-Length.
func TestGetBodyReadError(t *testing.T) {
	errRead := errors.New("body cut short")
	c := New(doerFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errRead))),
			Request:    req,
		}, nil
	}))

	body, err := c.Get("https://example.org/file.txt", nil)
	if !errors.Is(err, errRead) {
		t.Errorf("err = %v, want the read error", err)
	}
	if body != nil {
		t.Errorf("body = %q, want nil", body)
	}
}

func TestGetInvalidURL(t *testing.T) {
	_, err := New(nil).Get("hktp://bad url", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestNewDefaultsToATimeout(t *testing.T) {
	c := New(nil)

	hc, ok := c.doer.(*http.Client)
	if !ok {
		t.Fatalf("doer is %T, want *http.Client", c.doer)
	}
	if hc.Timeout == 0 {
		t.Error("default client has no timeout")
	}
}

func TestGetForbiddenWaitsForTheRateLimitReset(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusForbidden, rateReset: "1030", remaining: "0"})

	body, err := c.Get(url, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(body) != "body" {
		t.Errorf("body = %q, want %q", body, "body")
	}
	if want := []time.Duration{30 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetForbiddenWithQuotaLeftIsNotRetried(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusForbidden, rateReset: "1030", remaining: "12"})

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if len(*waits) != 0 {
		t.Errorf("waited %v, want no wait", *waits)
	}
}

func TestGetForbiddenWithNoQuotaLeftAndNoResetIsNotRetried(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusForbidden, remaining: "0"})

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if len(*waits) != 0 {
		t.Errorf("waited %v, want no wait", *waits)
	}
}

func TestGetRateLimitResetInThePastRetriesAtOnce(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusTooManyRequests, rateReset: "900"})

	if _, err := c.Get(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{0}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetRetryAfterWinsOverTheRateLimitReset(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusTooManyRequests, retryAfter: "3", rateReset: "1030"})

	if _, err := c.Get(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{3 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetGivesUpSoonerWithoutAWaitFromTheServer(t *testing.T) {
	steps := make([]step, maxBlindAttempts+1)
	for i := range steps {
		steps[i] = step{status: http.StatusTooManyRequests}
	}
	c, url, waits := newClient(t, steps...)

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want ErrRateLimited", err)
	}
	if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetCapsTheWaitTheServerAsksFor(t *testing.T) {
	c, url, waits := newClient(t,
		step{status: http.StatusTooManyRequests, retryAfter: "86400"},
		step{status: http.StatusForbidden, rateReset: "90000", remaining: "0"},
	)

	if _, err := c.Get(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{maxRetryWait, maxRetryWait}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetHonorsARetryAfterDate(t *testing.T) {
	date := time.Unix(1007, 0).UTC().Format(http.TimeFormat)
	c, url, waits := newClient(t, step{status: http.StatusTooManyRequests, retryAfter: date})

	if _, err := c.Get(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{7 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

func TestGetIgnoresANegativeRetryAfter(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusTooManyRequests, retryAfter: "-5"})

	if _, err := c.Get(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []time.Duration{time.Minute}; !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

// TestGetWithContextAlreadyCancelled verifies that a pre-cancelled context returns immediately.
func TestGetWithContextAlreadyCancelled(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("body"))
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	client := New(nil)
	_, err := client.GetWithContext(ctx, ts.URL, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetWithContext() error = %v, want context canceled", err)
	}
}

func TestGetCountsBlindRetriesOnTheirOwn(t *testing.T) {
	steps := make([]step, 0, 4+maxBlindAttempts)
	steps = append(steps, []step{
		{status: http.StatusTooManyRequests, retryAfter: "1"},
		{status: http.StatusTooManyRequests, retryAfter: "1"},
		{status: http.StatusTooManyRequests, retryAfter: "1"},
		{status: http.StatusTooManyRequests, retryAfter: "1"},
	}...)
	for range maxBlindAttempts {
		steps = append(steps, step{status: http.StatusTooManyRequests})
	}
	c, url, waits := newClient(t, steps...)

	_, err := c.Get(url, nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want ErrRateLimited", err)
	}
	want := []time.Duration{
		time.Second, time.Second, time.Second, time.Second,
		time.Minute, 2 * time.Minute, 4 * time.Minute,
	}
	if !slices.Equal(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGetTransportErrorOmitsURL(t *testing.T) {
	errDial := errors.New("dial tcp: lookup example.invalid: no such host")
	c := New(doerFunc(func(req *http.Request) (*http.Response, error) {
		return nil, &neturl.Error{Op: "Get", URL: req.URL.String(), Err: errDial}
	}))

	_, err := c.Get("https://example.invalid/x/y.git", nil)
	if !errors.Is(err, errDial) {
		t.Fatalf("err = %v, want %v", err, errDial)
	}
	if err.Error() != errDial.Error() {
		t.Errorf("err = %q, want only the cause %q", err, errDial)
	}
}

// sizedServer answers 200 with size bytes, advertising the length when
// withLength is set, and reports how many bytes the client read.
func sizedServer(t *testing.T, size int, withLength bool) (string, func() int) {
	t.Helper()

	var (
		mu   sync.Mutex
		sent int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if withLength {
			w.Header().Set("Content-Length", strconv.Itoa(size))
		}

		chunk := make([]byte, 32<<10)

		for written := 0; written < size; {
			n, err := w.Write(chunk[:min(len(chunk), size-written)])
			written += n

			mu.Lock()
			sent += n
			mu.Unlock()

			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	return srv.URL, func() int {
		srv.Close()

		mu.Lock()
		defer mu.Unlock()

		return sent
	}
}

func TestCheckDoesNotReadTheBody(t *testing.T) {
	const size = 64 << 20

	for _, withLength := range []bool{true, false} {
		t.Run(strconv.FormatBool(withLength), func(t *testing.T) {
			url, sent := sizedServer(t, size, withLength)

			if err := New(nil).Check(url, nil); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if n := sent(); n >= size {
				t.Errorf("server sent all %d bytes, want the check to stop at the status", n)
			}
		})
	}
}

func TestCheckReturnsTheStatusErrors(t *testing.T) {
	c, url, _ := newClient(t, step{status: http.StatusNotFound})

	if err := c.Check(url, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}

	c, url, _ = newClient(t, step{status: http.StatusInternalServerError})

	if err := c.Check(url, nil); !errors.Is(err, ErrUnexpectedStatus) {
		t.Errorf("err = %v, want ErrUnexpectedStatus", err)
	}
}

func TestCheckRetriesOnRateLimit(t *testing.T) {
	c, url, waits := newClient(t, step{status: http.StatusTooManyRequests, retryAfter: "2"})

	if err := c.Check(url, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !slices.Equal(*waits, []time.Duration{2 * time.Second}) {
		t.Errorf("waits = %v, want [2s]", *waits)
	}
}

func TestGetKeepsTheSizeCap(t *testing.T) {
	for _, withLength := range []bool{true, false} {
		t.Run(strconv.FormatBool(withLength), func(t *testing.T) {
			url, _ := sizedServer(t, int(netutil.MaxResponseBytes)+1, withLength)

			_, err := New(netutil.SafeHTTPClient(time.Minute, true)).Get(url, nil)
			if !errors.Is(err, netutil.ErrResponseTooLarge) {
				t.Errorf("err = %v, want ErrResponseTooLarge", err)
			}
		})
	}
}

func TestGetServerUnavailable(t *testing.T) {
	for _, status := range []int{
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		http.StatusInternalServerError, http.StatusNotImplemented, http.StatusNotFound, http.StatusForbidden,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c, url, waits := newClient(t, step{status: status})
			_, err := c.Get(url, nil)
			want := status == 502 || status == 503 || status == 504
			if errors.Is(err, ErrServerUnavailable) != want {
				t.Errorf("Get() = %v, want server unavailable: %v", err, want)
			}
			if want && !strings.Contains(err.Error(), http.StatusText(status)) {
				t.Errorf("error %v does not name the status", err)
			}
			if len(*waits) != 0 {
				t.Errorf("waited %v, want no wait", *waits)
			}
		})
	}
}

func TestCheckServerUnavailable(t *testing.T) {
	for _, status := range []int{
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		http.StatusInternalServerError, http.StatusNotImplemented, http.StatusNotFound, http.StatusForbidden,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c, url, waits := newClient(t, step{status: status})
			err := c.Check(url, nil)
			want := status == 502 || status == 503 || status == 504
			if errors.Is(err, ErrServerUnavailable) != want {
				t.Errorf("Check() = %v, want server unavailable: %v", err, want)
			}
			if want && !strings.Contains(err.Error(), http.StatusText(status)) {
				t.Errorf("error %v does not name the status", err)
			}
			if len(*waits) != 0 {
				t.Errorf("waited %v, want no wait", *waits)
			}
		})
	}
}
