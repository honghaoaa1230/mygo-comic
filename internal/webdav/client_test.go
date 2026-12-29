package webdav

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mygo-comic/internal/model"
)

func TestEncodeRemotePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/comics/Vol 1", "/comics/Vol%201"},
		{"/a #1/100% + a&b/测试漫画.cbz", "/a%20%231/100%25%20%2B%20a%26b/%E6%B5%8B%E8%AF%95%E6%BC%AB%E7%94%BB.cbz"},
		{"comics//sub/../dir/file name#2.jpg", "/comics/dir/file%20name%232.jpg"},
	}

	for _, tc := range cases {
		got := EncodeRemotePath(tc.in)
		if got != tc.want {
			t.Fatalf("EncodeRemotePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
		unescaped, err := url.PathUnescape(got)
		if err != nil {
			t.Fatalf("PathUnescape(%q) failed: %v", got, err)
		}
		if cleanWant := model.CleanRemotePath(tc.in); unescaped != cleanWant {
			t.Fatalf("round-trip mismatch for %q: got %q, want %q", tc.in, unescaped, cleanWant)
		}
	}
}

func TestListDir_AlistXML_FilterSortAndSelfSkip(t *testing.T) {
	var methodsMu sync.Mutex
	var seenMethods []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methodsMu.Lock()
		seenMethods = append(seenMethods, r.Method)
		methodsMu.Unlock()

		if r.Method != "PROPFIND" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Depth") != "1" {
			http.Error(w, "expected Depth: 1", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/dav/Manga%20%231/</D:href>
    <D:propstat>
      <D:prop>
        <D:displayname>Manga #1</D:displayname>
        <D:resourcetype><D:collection/></D:resourcetype>
        <D:getlastmodified>Mon, 02 Jan 2006 15:04:05 GMT</D:getlastmodified>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/.DS_Store</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>6148</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/._01.jpg</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>4096</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/10.jpg</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>2048</D:getcontentlength>
        <D:getlastmodified>Tue, 03 Jan 2006 15:04:05 GMT</D:getlastmodified>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/2.jpg</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>1024</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/Vol%2010/</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/></D:resourcetype>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/Vol%202/</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/></D:resourcetype>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
    <D:propstat>
      <D:prop><D:getcontentlength/></D:prop>
      <D:status>HTTP/1.1 404 Not Found</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/%E7%AC%AC1%E8%AF%9D.cbz</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>99999</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/Manga%20%231/guide.pdf</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>555</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`)
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{
		ID:       "s1",
		Name:     "Alist",
		BaseURL:  srv.URL,
		RootPath: "/dav",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	entries, err := client.ListDir(context.Background(), "/Manga #1", false)
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}

	wantOrder := []struct {
		name string
		path string
		kind model.EntryKind
		size int64
	}{
		{"Vol 2", "/Manga #1/Vol 2", model.KindDir, 0},
		{"Vol 10", "/Manga #1/Vol 10", model.KindDir, 0},
		{"2.jpg", "/Manga #1/2.jpg", model.KindImage, 1024},
		{"10.jpg", "/Manga #1/10.jpg", model.KindImage, 2048},
		{"guide.pdf", "/Manga #1/guide.pdf", model.KindPDF, 555},
		{"第1话.cbz", "/Manga #1/第1话.cbz", model.KindArchive, 99999},
	}

	if len(entries) != len(wantOrder) {
		t.Fatalf("got %d entries, want %d: %+v", len(entries), len(wantOrder), entries)
	}
	for i, w := range wantOrder {
		e := entries[i]
		if e.Name != w.name || e.Path != w.path || e.Kind != w.kind || e.Size != w.size {
			t.Errorf("entry[%d] = %+v, want %+v", i, e, w)
		}
	}

	// Verify strictly read-only methods sent.
	methodsMu.Lock()
	defer methodsMu.Unlock()
	for _, m := range seenMethods {
		if m != "PROPFIND" && m != "GET" {
			t.Fatalf("unexpected non-read-only method %q", m)
		}
	}
}

func TestListDir_CacheAndInflightDedup(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			<-gate
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<multistatus xmlns="DAV:">
  <response><href>/sub/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>
  <response><href>/sub/01.png</href><propstat><prop><getcontentlength>123</getcontentlength><resourcetype/></prop><status>HTTP/1.1 200 OK</status></propstat></response>
</multistatus>`)
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, err := client.ListDir(context.Background(), "/sub", false)
			if err != nil {
				errs <- err
				return
			}
			if len(entries) != 1 || entries[0].Name != "01.png" {
				errs <- fmt.Errorf("unexpected entries: %+v", entries)
			}
		}()
	}

	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 PROPFIND for 10 concurrent ListDir calls, got %d", got)
	}

	// Second call within 5s TTL uses cache.
	if _, err := client.ListDir(context.Background(), "/sub", false); err != nil {
		t.Fatalf("cached ListDir: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected cache hit (still 1 PROPFIND), got %d", got)
	}

	// forceFresh bypasses cache.
	if _, err := client.ListDir(context.Background(), "/sub", true); err != nil {
		t.Fatalf("forceFresh ListDir: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 PROPFINDs after forceFresh, got %d", got)
	}

	// ClearCache forces next non-fresh call to fetch again.
	client.ClearCache()
	if _, err := client.ListDir(context.Background(), "/sub", false); err != nil {
		t.Fatalf("post-ClearCache ListDir: %v", err)
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("expected 3 PROPFINDs after ClearCache, got %d", got)
	}
}

func TestBasicAuthAndReadOnlyEnforcement(t *testing.T) {
	const user = "reader"
	const pass = "s3cr3t"
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))

	var seenMethods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethods = append(seenMethods, r.Method)
		if r.Header.Get("Authorization") != wantAuth {
			w.Header().Set("WWW-Authenticate", `Basic realm="comic"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == "PROPFIND" {
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/hello.txt</d:href><d:propstat><d:prop><d:getcontentlength>5</d:getcontentlength><d:resourcetype/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "hello")
			return
		}
		http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{
		BaseURL:  srv.URL,
		Username: user,
		Password: pass,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	entries, err := client.ListDir(context.Background(), "/", false)
	if err != nil {
		t.Fatalf("ListDir with Basic auth: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	data, err := client.GetBytes(context.Background(), "/hello.txt")
	if err != nil {
		t.Fatalf("GetBytes: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("GetBytes = %q, want %q", data, "hello")
	}

	if !slices.Equal(seenMethods, []string{"PROPFIND", "GET"}) {
		t.Fatalf("seenMethods = %v, want [PROPFIND GET]", seenMethods)
	}

	// Verify write methods are strictly blocked inside doRequest.
	u, _ := url.Parse(srv.URL + "/hello.txt")
	for _, forbidden := range []string{"PUT", "POST", "MKCOL", "DELETE", "MOVE", "COPY"} {
		if _, err := client.doRequest(context.Background(), forbidden, u, nil, nil); err == nil {
			t.Fatalf("expected forbidden error for method %s", forbidden)
		}
	}
}

func TestDigestAuthFallbackAndCrossOriginRedirect(t *testing.T) {
	const user = "alice"
	const pass = "wonderland"
	const realm = "webdav-digest"
	const nonce = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
	const opaque = "5ccc069c403ebaf9f0171e9517f40e41"

	md5Str := func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	}

	var foreignSawAuth atomic.Bool
	foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			foreignSawAuth.Store(true)
		}
		_, _ = io.WriteString(w, "redirected-payload")
	}))
	defer foreignSrv.Close()

	var authAttempts atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-out" {
			http.Redirect(w, r, foreignSrv.URL+"/target", http.StatusFound)
			return
		}

		authz := r.Header.Get("Authorization")
		if !strings.HasPrefix(authz, "Digest ") {
			authAttempts.Add(1)
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s", opaque="%s", algorithm=MD5`, realm, nonce, opaque))
			http.Error(w, "digest required", http.StatusUnauthorized)
			return
		}

		params := parseDigestParams(strings.TrimPrefix(authz, "Digest "))
		ha1 := md5Str(user + ":" + realm + ":" + pass)
		ha2 := md5Str(r.Method + ":" + params["uri"])
		expected := md5Str(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, params["nc"], params["cnonce"], ha2))
		if params["username"] != user || params["response"] != expected {
			http.Error(w, "bad digest", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "digest-ok")
	}))
	defer primarySrv.Close()

	client, err := NewClient(model.ServerConfig{
		BaseURL:  primarySrv.URL,
		Username: user,
		Password: pass,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	got, err := client.GetBytes(context.Background(), "/secret.txt")
	if err != nil {
		t.Fatalf("GetBytes digest: %v", err)
	}
	if string(got) != "digest-ok" {
		t.Fatalf("got %q, want digest-ok", got)
	}
	if authAttempts.Load() != 1 {
		t.Fatalf("expected 1 Basic->Digest challenge fallback, got %d", authAttempts.Load())
	}

	// Second request reuses cached Digest challenge without 401 round-trip.
	got2, err := client.GetBytes(context.Background(), "/secret2.txt")
	if err != nil || string(got2) != "digest-ok" {
		t.Fatalf("second digest GET failed: %q, %v", got2, err)
	}
	if authAttempts.Load() != 1 {
		t.Fatalf("expected cached digest reuse (still 1 challenge), got %d", authAttempts.Load())
	}

	// Cross-origin redirect must strip Authorization header.
	redirBody, err := client.GetBytes(context.Background(), "/redirect-out")
	if err != nil {
		t.Fatalf("cross-origin redirect GetBytes: %v", err)
	}
	if string(redirBody) != "redirected-payload" {
		t.Fatalf("got %q, want redirected-payload", redirBody)
	}
	if foreignSawAuth.Load() {
		t.Fatal("Authorization header leaked across cross-origin redirect!")
	}
}

func TestGetRange_206And200SafeSlice(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), 4096) // 64KB
	const hugeTotal = 1024 * 1024 * 1024                     // simulated 1GB stream on /huge

	var hugeBytesSent atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/partial":
			rng := r.Header.Get("Range")
			if !strings.HasPrefix(rng, "bytes=") {
				http.Error(w, "missing range", http.StatusBadRequest)
				return
			}
			parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if start >= int64(len(payload)) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if end >= int64(len(payload)) {
				end = int64(len(payload)) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])

		case "/full200":
			// Server ignores Range header and streams a huge 1GB file; client must abort early.
			w.Header().Set("Content-Length", strconv.Itoa(hugeTotal))
			w.WriteHeader(http.StatusOK)
			chunk := bytes.Repeat([]byte("ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"), 1024) // 32KB
			var sent int64
			for sent < hugeTotal {
				n, err := w.Write(chunk)
				hugeBytesSent.Add(int64(n))
				if err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				sent += int64(n)
			}
		}
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	// 206 Partial Content
	data, total, err := client.GetRange(context.Background(), "/partial", 100, 199)
	if err != nil {
		t.Fatalf("GetRange 206: %v", err)
	}
	if total != int64(len(payload)) {
		t.Fatalf("total = %d, want %d", total, len(payload))
	}
	if !bytes.Equal(data, payload[100:200]) {
		t.Fatal("206 range payload mismatch")
	}

	// 416 Range Not Satisfiable
	_, totalEOF, err := client.GetRange(context.Background(), "/partial", int64(len(payload)+10), int64(len(payload)+20))
	if err != io.EOF || totalEOF != int64(len(payload)) {
		t.Fatalf("expected (io.EOF, %d), got (%v, %d)", len(payload), err, totalEOF)
	}

	// 200 OK safe slicing without downloading 1GB
	slice200, total200, err := client.GetRange(context.Background(), "/full200", 1024, 2047)
	if err != nil {
		t.Fatalf("GetRange 200: %v", err)
	}
	if total200 != hugeTotal {
		t.Fatalf("total200 = %d, want %d", total200, hugeTotal)
	}
	if len(slice200) != 1024 {
		t.Fatalf("slice200 len = %d, want 1024", len(slice200))
	}
	// Verify we did not download the 1GB file (should be well under a few MB).
	if sent := hugeBytesSent.Load(); sent > 16*1024*1024 {
		t.Fatalf("server wrote too many bytes (%d) before connection closed", sent)
	}
}

func TestRangeReaderAt_RealZipAndDedup(t *testing.T) {
	// Build a real in-memory ZIP spanning multiple 64KB chunks (~260KB).
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)

	files := map[string][]byte{
		"001.jpg":    bytes.Repeat([]byte{0xAA, 0xBB, 0xCC, 0xDD}, 25000), // 100KB
		"002.png":    bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 30000), // 120KB
		"第3页/note": []byte("hello comic reader over webdav range!"),
	}

	// Store uncompressed so central directory + file payloads span multiple 64KB chunks cleanly.
	for name, content := range files {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Store,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("Write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}

	zipBytes := zipBuf.Bytes()
	var rangeCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "only GET allowed", http.StatusMethodNotAllowed)
			return
		}
		rangeCalls.Add(1)
		rng := r.Header.Get("Range")
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(zipBytes)) {
			end = int64(len(zipBytes)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(zipBytes)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(zipBytes[start : end+1])
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	ra := client.NewReaderAt("/comics/test.cbz", int64(len(zipBytes)))
	zr, err := zip.NewReader(ra, int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}

	// Read all entries concurrently to exercise chunk caching and per-chunk deduplication.
	var wg sync.WaitGroup
	errs := make(chan error, len(zr.File)*2)
	for range 2 {
		for _, f := range zr.File {
			wg.Add(1)
			go func(zf *zip.File) {
				defer wg.Done()
				rc, err := zf.Open()
				if err != nil {
					errs <- err
					return
				}
				got, err := io.ReadAll(rc)
				rc.Close()
				if err != nil {
					errs <- err
					return
				}
				want := files[zf.Name]
				if !bytes.Equal(got, want) {
					errs <- fmt.Errorf("file %s content mismatch: got %d bytes, want %d", zf.Name, len(got), len(want))
				}
			}(f)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Total chunks for ~220KB file is 4 chunks; even with 2 full concurrent passes,
	// HTTP Range requests must be <= number of chunks (4).
	maxExpectedChunks := int32((int64(len(zipBytes))+chunkSize-1)/chunkSize) + 1
	if got := rangeCalls.Load(); got > maxExpectedChunks {
		t.Fatalf("too many HTTP Range requests: got %d, want <= %d", got, maxExpectedChunks)
	}
}

func TestStat_PropfindAndHeadFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dav/book.pdf":
			if r.Method != "PROPFIND" || r.Header.Get("Depth") != "0" {
				http.Error(w, "bad stat propfind", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/dav/book.pdf</D:href>
    <D:propstat>
      <D:prop>
        <D:getcontentlength>4242</D:getcontentlength>
        <D:resourcetype/>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`)
		case "/dav/headonly.jpg":
			if r.Method == "PROPFIND" {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Length", "777")
				w.WriteHeader(http.StatusOK)
				return
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{BaseURL: srv.URL, RootPath: "/dav"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	e, err := client.Stat(context.Background(), "/book.pdf")
	if err != nil {
		t.Fatalf("Stat PROPFIND: %v", err)
	}
	if e.Kind != model.KindPDF || e.Size != 4242 || e.Path != "/book.pdf" {
		t.Fatalf("unexpected Stat entry: %+v", e)
	}

	e2, err := client.Stat(context.Background(), "/headonly.jpg")
	if err != nil {
		t.Fatalf("Stat HEAD fallback: %v", err)
	}
	if e2.Kind != model.KindImage || e2.Size != 777 || e2.Path != "/headonly.jpg" {
		t.Fatalf("unexpected HEAD fallback entry: %+v", e2)
	}
}

func TestOpenRangeStreamAndSameOriginRedirect(t *testing.T) {
	const wantAuth = "Basic dXNlcjpwYXNz"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuth {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/old/dir/":
			http.Redirect(w, r, "/new/dir/", http.StatusMovedPermanently)
		case "/new/dir/":
			if r.Method != "PROPFIND" {
				http.Error(w, "expected PROPFIND preserved on 301", http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<D:multistatus xmlns:D="DAV:">
  <D:response><D:href>/new/dir/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
  <D:response><D:href>/new/dir/book.pdf</D:href><D:propstat><D:prop><D:getcontentlength>10</D:getcontentlength><D:resourcetype/></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
</D:multistatus>`)
		case "/book.pdf":
			if r.Header.Get("Range") != "bytes=2-5" {
				http.Error(w, "bad range", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", "bytes 2-5/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "2345")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewClient(model.ServerConfig{
		BaseURL:  srv.URL,
		Username: "user",
		Password: "pass",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	entries, err := client.ListDir(context.Background(), "/old/dir", false)
	if err != nil {
		t.Fatalf("ListDir same-origin redirect: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "book.pdf" {
		t.Fatalf("unexpected entries after redirect: %+v", entries)
	}

	resp, err := client.OpenRangeStream(context.Background(), "/book.pdf", "bytes=2-5")
	if err != nil {
		t.Fatalf("OpenRangeStream: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll OpenRangeStream: %v", err)
	}
	if string(body) != "2345" {
		t.Fatalf("OpenRangeStream body = %q, want %q", body, "2345")
	}
}
