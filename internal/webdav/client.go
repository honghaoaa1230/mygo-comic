package webdav

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mygo-comic/internal/model"
)

const (
	methodPropfind = "PROPFIND"

	dirCacheTTL      = 5 * time.Second
	maxRedirects     = 5
	requestTimeout   = 30 * time.Second
	propfindDepth0   = "0"
	propfindDepth1   = "1"
	propfindBodyXML  = `<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:displayname/><D:getcontentlength/><D:getlastmodified/><D:resourcetype/></D:prop></D:propfind>`
	maxDrainOnClose  = 256 * 1024
)

var (
	// ErrNotFound is returned when a remote resource does not exist (HTTP 404).
	ErrNotFound = errors.New("webdav: resource not found")
	// ErrUnauthorized is returned when authentication fails (HTTP 401/403).
	ErrUnauthorized = errors.New("webdav: unauthorized")
)

type dirCacheEntry struct {
	entries   []model.Entry
	expiresAt time.Time
}

type dirFlight struct {
	done    chan struct{}
	entries []model.Entry
	err     error
}

type digestChallenge struct {
	realm     string
	nonce     string
	opaque    string
	qop       string
	algorithm string
	nc        atomic.Uint64
}

// Client is a high-speed, strictly read-only WebDAV client.
// Only PROPFIND, GET, and HEAD (as Stat fallback) requests are ever sent.
type Client struct {
	cfg        model.ServerConfig
	baseURL    *url.URL
	prefixPath string // cleaned base path + rootPath, e.g. "" or "/dav/ssd"
	basicAuth  string

	transport  *http.Transport
	httpClient *http.Client

	baseCtx    context.Context
	baseCancel context.CancelFunc

	authMu sync.RWMutex
	digest *digestChallenge

	cacheMu  sync.Mutex
	dirCache map[string]dirCacheEntry
	flights  map[string]*dirFlight
}

// NewClient constructs a read-only WebDAV Client for cfg using a tuned HTTP/1.1 keep-alive transport.
func NewClient(cfg model.ServerConfig) (*Client, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, errors.New("webdav: baseUrl is required")
	}
	u, err := url.Parse(rawBase)
	if err != nil {
		return nil, fmt.Errorf("webdav: invalid baseUrl: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webdav: baseUrl must be http/https with host: %q", rawBase)
	}
	u.Scheme = scheme

	basePath := strings.TrimRight(u.Path, "/")
	rootPath := model.CleanRemotePath(cfg.RootPath)
	prefixPath := basePath
	if rootPath != "/" {
		prefixPath = basePath + rootPath
	}
	prefixPath = strings.TrimRight(prefixPath, "/")

	// Strip path/query/fragment from stored origin baseURL.
	originURL := &url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
	}

	var basicAuth string
	if cfg.Username != "" || cfg.Password != "" {
		token := base64.StdEncoding.EncodeToString([]byte(cfg.Username + ":" + cfg.Password))
		basicAuth = "Basic " + token
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableCompression:    false,
		ForceAttemptHTTP2:     false,
	}

	httpClient := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())

	return &Client{
		cfg:        cfg,
		baseURL:    originURL,
		prefixPath: prefixPath,
		basicAuth:  basicAuth,
		transport:  transport,
		httpClient: httpClient,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		dirCache:   make(map[string]dirCacheEntry),
		flights:    make(map[string]*dirFlight),
	}, nil
}

// Config returns a copy of the server configuration used by this client.
func (c *Client) Config() model.ServerConfig {
	return c.cfg
}

// ClearCache clears all cached directory listings.
func (c *Client) ClearCache() {
	c.cacheMu.Lock()
	clear(c.dirCache)
	c.cacheMu.Unlock()
}

// Close cancels in-flight shared requests and closes idle HTTP connections.
func (c *Client) Close() {
	c.baseCancel()
	c.transport.CloseIdleConnections()
}

// EncodeRemotePath percent-encodes each path segment cleanly for WebDAV URLs,
// handling spaces, #, %, +, &, and non-ASCII/CJK characters.
func EncodeRemotePath(remotePath string) string {
	clean := model.CleanRemotePath(remotePath)
	if clean == "/" {
		return "/"
	}
	parts := strings.Split(clean, "/")
	encoded := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		encoded = append(encoded, encodeSegment(seg))
	}
	return "/" + strings.Join(encoded, "/")
}

func encodeSegment(seg string) string {
	s := url.PathEscape(seg)
	// PathEscape leaves '+' and '&' unescaped per RFC 3986 sub-delims, but some
	// WebDAV proxies/servers mishandle them if query-unescaped; escape both cleanly.
	s = strings.ReplaceAll(s, "+", "%2B")
	s = strings.ReplaceAll(s, "&", "%26")
	return s
}

func (c *Client) buildURL(remotePath string, trailingSlash bool) (*url.URL, error) {
	clean := model.CleanRemotePath(remotePath)
	fullClean := clean
	if c.prefixPath != "" {
		if clean == "/" {
			fullClean = c.prefixPath
		} else if clean == c.prefixPath || strings.HasPrefix(clean, c.prefixPath+"/") {
			fullClean = clean
		} else {
			fullClean = c.prefixPath + clean
		}
	}
	encodedPath := EncodeRemotePath(fullClean)
	if trailingSlash && !strings.HasSuffix(encodedPath, "/") {
		encodedPath += "/"
	}
	rawURL := c.baseURL.Scheme + "://" + c.baseURL.Host + encodedPath
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("webdav: build URL for %q: %w", remotePath, err)
	}
	return u, nil
}

// ListDir lists the direct children of remotePath using PROPFIND Depth: 1.
// Results are cached for 5 seconds and concurrent requests for the same path
// share a single in-flight PROPFIND unless forceFresh is true.
func (c *Client) ListDir(ctx context.Context, remotePath string, forceFresh bool) ([]model.Entry, error) {
	cleanPath := model.CleanRemotePath(remotePath)

	if !forceFresh {
		c.cacheMu.Lock()
		if cached, ok := c.dirCache[cleanPath]; ok && time.Now().Before(cached.expiresAt) {
			out := cloneEntries(cached.entries)
			c.cacheMu.Unlock()
			return out, nil
		}
		if flight, ok := c.flights[cleanPath]; ok {
			c.cacheMu.Unlock()
			return c.waitFlight(ctx, flight)
		}
		flight := &dirFlight{done: make(chan struct{})}
		c.flights[cleanPath] = flight
		c.cacheMu.Unlock()

		// Run shared PROPFIND detached from single caller cancellation, bounded by client baseCtx & timeout.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
		stopWatch := context.AfterFunc(c.baseCtx, cancel)
		entries, err := c.fetchDir(fetchCtx, cleanPath)
		stopWatch()
		cancel()

		c.cacheMu.Lock()
		if err == nil {
			c.dirCache[cleanPath] = dirCacheEntry{
				entries:   cloneEntries(entries),
				expiresAt: time.Now().Add(dirCacheTTL),
			}
		}
		delete(c.flights, cleanPath)
		flight.entries = entries
		flight.err = err
		close(flight.done)
		c.cacheMu.Unlock()

		if err != nil {
			return nil, err
		}
		return cloneEntries(entries), nil
	}

	entries, err := c.fetchDir(ctx, cleanPath)
	if err != nil {
		return nil, err
	}
	c.cacheMu.Lock()
	c.dirCache[cleanPath] = dirCacheEntry{
		entries:   cloneEntries(entries),
		expiresAt: time.Now().Add(dirCacheTTL),
	}
	c.cacheMu.Unlock()
	return cloneEntries(entries), nil
}

func (c *Client) waitFlight(ctx context.Context, flight *dirFlight) ([]model.Entry, error) {
	select {
	case <-flight.done:
		if flight.err != nil {
			return nil, flight.err
		}
		return cloneEntries(flight.entries), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Client) fetchDir(ctx context.Context, cleanPath string) ([]model.Entry, error) {
	u, err := c.buildURL(cleanPath, true)
	if err != nil {
		return nil, err
	}

	headers := http.Header{
		"Depth":        {propfindDepth1},
		"Content-Type": {"application/xml; charset=utf-8"},
	}
	resp, err := c.doRequest(ctx, methodPropfind, u, headers, []byte(propfindBodyXML))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkStatus(resp); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		return nil, err
	}

	ms, err := parseMultistatus(resp.Body)
	if err != nil {
		return nil, err
	}

	selfPath := cleanPath
	if resp.Request != nil && resp.Request.URL != nil {
		if finalPath := c.hrefToRemotePath(resp.Request.URL.EscapedPath()); finalPath != "" {
			selfPath = finalPath
		}
	}

	entries := make([]model.Entry, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		entryPath := c.hrefToRemotePath(r.Href)
		if entryPath == "" || entryPath == cleanPath || entryPath == selfPath {
			continue
		}
		name := path.Base(entryPath)
		if name == "" || name == "." || name == "/" {
			continue
		}
		if model.IsIgnoredName(name) {
			continue
		}
		props := r.mergedOKProps()
		isDir := props.isDir
		if !isDir && strings.HasSuffix(strings.TrimSpace(r.Href), "/") && props.contentLength <= 0 {
			isDir = true
		}

		entries = append(entries, model.Entry{
			Name:    name,
			Path:    entryPath,
			Kind:    model.ClassifyFile(name, isDir),
			Size:    props.contentLength,
			ModTime: props.modTime,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		di := entries[i].Kind == model.KindDir
		dj := entries[j].Kind == model.KindDir
		if di != dj {
			return di
		}
		return model.NaturalLess(entries[i].Name, entries[j].Name)
	})

	return entries, nil
}

// Stat retrieves metadata for a single remote path via PROPFIND Depth: 0,
// falling back to HEAD if the server does not support PROPFIND.
func (c *Client) Stat(ctx context.Context, remotePath string) (model.Entry, error) {
	cleanPath := model.CleanRemotePath(remotePath)
	u, err := c.buildURL(cleanPath, false)
	if err != nil {
		return model.Entry{}, err
	}

	headers := http.Header{
		"Depth":        {propfindDepth0},
		"Content-Type": {"application/xml; charset=utf-8"},
	}
	resp, err := c.doRequest(ctx, methodPropfind, u, headers, []byte(propfindBodyXML))
	if err != nil {
		return model.Entry{}, err
	}

	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		resp.Body.Close()
		return c.statViaHead(ctx, u, cleanPath)
	}

	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		return model.Entry{}, err
	}

	ms, err := parseMultistatus(resp.Body)
	if err != nil {
		return model.Entry{}, err
	}
	if len(ms.Responses) == 0 {
		return model.Entry{}, ErrNotFound
	}

	// Prefer the response whose path matches cleanPath; otherwise take the first.
	chosen := ms.Responses[0]
	for _, r := range ms.Responses {
		if c.hrefToRemotePath(r.Href) == cleanPath {
			chosen = r
			break
		}
	}

	props := chosen.mergedOKProps()
	isDir := props.isDir
	if !isDir && strings.HasSuffix(strings.TrimSpace(chosen.Href), "/") && props.contentLength <= 0 {
		isDir = true
	}

	name := path.Base(cleanPath)
	if cleanPath == "/" {
		name = "/"
		isDir = true
	}

	return model.Entry{
		Name:    name,
		Path:    cleanPath,
		Kind:    model.ClassifyFile(name, isDir),
		Size:    props.contentLength,
		ModTime: props.modTime,
	}, nil
}

func (c *Client) statViaHead(ctx context.Context, u *url.URL, cleanPath string) (model.Entry, error) {
	resp, err := c.doRequest(ctx, http.MethodHead, u, nil, nil)
	if err != nil {
		return model.Entry{}, err
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return model.Entry{}, err
	}

	var size int64
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n >= 0 {
			size = n
		}
	}
	var modTime int64
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		modTime = parseDAVTime(lm)
	}

	name := path.Base(cleanPath)
	isDir := cleanPath == "/"
	return model.Entry{
		Name:    name,
		Path:    cleanPath,
		Kind:    model.ClassifyFile(name, isDir),
		Size:    size,
		ModTime: modTime,
	}, nil
}

// GetBytes downloads the entire remote file into memory via GET.
func (c *Client) GetBytes(ctx context.Context, remotePath string) ([]byte, error) {
	u, err := c.buildURL(remotePath, false)
	if err != nil {
		return nil, err
	}
	resp, err := c.doRequest(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkStatus(resp); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		return nil, err
	}

	return io.ReadAll(resp.Body)
}

// GetRange fetches the inclusive byte range [start, end] of remotePath.
// It handles both 206 Partial Content (parsing Content-Range) and 200 OK
// (safely slicing without downloading huge files).
func (c *Client) GetRange(ctx context.Context, remotePath string, start, end int64) ([]byte, int64, error) {
	if start < 0 || end < start {
		return nil, -1, fmt.Errorf("webdav: invalid byte range %d-%d", start, end)
	}
	u, err := c.buildURL(remotePath, false)
	if err != nil {
		return nil, -1, err
	}

	headers := http.Header{
		"Range": {fmt.Sprintf("bytes=%d-%d", start, end)},
	}
	resp, err := c.doRequest(ctx, http.MethodGet, u, headers, nil)
	if err != nil {
		return nil, -1, err
	}

	wantLen := end - start + 1

	switch resp.StatusCode {
	case http.StatusPartialContent:
		defer resp.Body.Close()
		totalSize := parseContentRangeTotal(resp.Header.Get("Content-Range"))
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, wantLen))
		if readErr != nil {
			return nil, totalSize, readErr
		}
		return data, totalSize, nil

	case http.StatusOK:
		totalSize := int64(-1)
		if resp.ContentLength >= 0 {
			totalSize = resp.ContentLength
		}

		if start > 0 {
			skipped, skipErr := io.CopyN(io.Discard, resp.Body, start)
			if skipErr != nil {
				resp.Body.Close()
				if errors.Is(skipErr, io.EOF) || errors.Is(skipErr, io.ErrUnexpectedEOF) {
					if totalSize < 0 {
						totalSize = skipped
					}
					return nil, totalSize, io.EOF
				}
				return nil, totalSize, skipErr
			}
		}

		data, readErr := io.ReadAll(io.LimitReader(resp.Body, wantLen))
		// Close immediately when remaining data could be huge so we don't download a 1GB file;
		// only drain tiny tails to keep connections reusable.
		if totalSize >= 0 && totalSize-(start+int64(len(data))) <= maxDrainOnClose {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		}
		resp.Body.Close()
		if readErr != nil {
			return nil, totalSize, readErr
		}
		return data, totalSize, nil

	case http.StatusRequestedRangeNotSatisfiable:
		totalSize := parseContentRangeTotal(resp.Header.Get("Content-Range"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		resp.Body.Close()
		return nil, totalSize, io.EOF

	default:
		err := checkStatus(resp)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		resp.Body.Close()
		return nil, -1, err
	}
}

// OpenRangeStream sends a GET request (with optional Range header) and returns the
// open *http.Response on 2xx status. Caller is responsible for closing resp.Body.
func (c *Client) OpenRangeStream(ctx context.Context, remotePath string, rangeHeader string) (*http.Response, error) {
	u, err := c.buildURL(remotePath, false)
	if err != nil {
		return nil, err
	}
	var headers http.Header
	if rangeHeader != "" {
		headers = http.Header{"Range": {rangeHeader}}
	}
	resp, err := c.doRequest(ctx, http.MethodGet, u, headers, nil)
	if err != nil {
		return nil, err
	}
	if err := checkStatus(resp); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// NewReaderAt returns a cached, chunk-deduplicated io.ReaderAt backed by HTTP Range requests.
func (c *Client) NewReaderAt(remotePath string, size int64) io.ReaderAt {
	return newRangeReaderAt(c, remotePath, size)
}

func (c *Client) hasCredentials() bool {
	return c.cfg.Username != "" || c.cfg.Password != ""
}

func (c *Client) doRequest(ctx context.Context, method string, targetURL *url.URL, extraHeaders http.Header, body []byte) (*http.Response, error) {
	if method != methodPropfind && method != http.MethodGet && method != http.MethodHead {
		return nil, fmt.Errorf("webdav: method %q is forbidden (read-only client)", method)
	}

	currentURL := targetURL
	currentMethod := method
	currentBody := body

	for hop := 0; hop <= maxRedirects; hop++ {
		allowAuth := sameOrigin(c.baseURL, currentURL)

		resp, err := c.execAttempt(ctx, currentMethod, currentURL, extraHeaders, currentBody, allowAuth)
		if err != nil {
			return nil, err
		}

		// Automatic RFC 2617 MD5 Digest fallback (or stale nonce refresh) on 401.
		if resp.StatusCode == http.StatusUnauthorized && allowAuth && c.hasCredentials() {
			if challenge := parseDigestChallenge(resp.Header.Values("WWW-Authenticate")); challenge != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
				resp.Body.Close()

				c.authMu.Lock()
				c.digest = challenge
				c.authMu.Unlock()

				resp, err = c.execAttempt(ctx, currentMethod, currentURL, extraHeaders, currentBody, true)
				if err != nil {
					return nil, err
				}
			}
		}

		if isRedirectStatus(resp.StatusCode) {
			loc := resp.Header.Get("Location")
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainOnClose))
			resp.Body.Close()

			if hop == maxRedirects {
				return nil, fmt.Errorf("webdav: stopped after %d redirects", maxRedirects)
			}
			if loc == "" {
				return nil, fmt.Errorf("webdav: redirect status %d missing Location header", resp.StatusCode)
			}
			nextURL, err := currentURL.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("webdav: invalid redirect location %q: %w", loc, err)
			}
			nextScheme := strings.ToLower(nextURL.Scheme)
			if nextScheme != "http" && nextScheme != "https" {
				return nil, fmt.Errorf("webdav: unsupported redirect scheme %q", nextURL.Scheme)
			}
			nextURL.Scheme = nextScheme

			if resp.StatusCode == http.StatusSeeOther && currentMethod != http.MethodHead {
				currentMethod = http.MethodGet
				currentBody = nil
			}
			currentURL = nextURL
			continue
		}

		return resp, nil
	}

	return nil, fmt.Errorf("webdav: stopped after %d redirects", maxRedirects)
}

func (c *Client) execAttempt(ctx context.Context, method string, targetURL *url.URL, extraHeaders http.Header, body []byte, allowAuth bool) (*http.Response, error) {
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL.String(), bodyReader)
	if err != nil {
		return nil, err
	}
	if len(body) > 0 {
		req.ContentLength = int64(len(body))
	}
	req.Header.Set("User-Agent", "mygo-comic/1.0")
	for k, vals := range extraHeaders {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	if allowAuth && c.hasCredentials() {
		c.authMu.RLock()
		d := c.digest
		c.authMu.RUnlock()

		if d != nil {
			if authHeader, ok := d.authorize(method, targetURL.RequestURI(), c.cfg.Username, c.cfg.Password); ok {
				req.Header.Set("Authorization", authHeader)
			} else if c.basicAuth != "" {
				req.Header.Set("Authorization", c.basicAuth)
			}
		} else if c.basicAuth != "" {
			req.Header.Set("Authorization", c.basicAuth)
		}
	}

	return c.httpClient.Do(req)
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	return strings.EqualFold(effectiveHostPort(a), effectiveHostPort(b))
}

func effectiveHostPort(u *url.URL) string {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return net.JoinHostPort(host, port)
}

func checkStatus(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: HTTP %d", ErrUnauthorized, resp.StatusCode)
	default:
		return fmt.Errorf("webdav: unexpected HTTP %d (%s)", resp.StatusCode, resp.Status)
	}
}

func (c *Client) hrefToRemotePath(href string) string {
	raw := strings.TrimSpace(href)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			if u.RawPath != "" {
				raw = u.RawPath
			} else {
				raw = u.Path
			}
		}
	} else if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}

	if unescaped, err := url.PathUnescape(raw); err == nil {
		raw = unescaped
	}
	cleaned := model.CleanRemotePath(raw)

	if c.prefixPath != "" {
		if cleaned == c.prefixPath {
			return "/"
		}
		if strings.HasPrefix(cleaned, c.prefixPath+"/") {
			return strings.TrimPrefix(cleaned, c.prefixPath)
		}
	}
	return cleaned
}

func parseContentRangeTotal(header string) int64 {
	if header == "" {
		return -1
	}
	slash := strings.LastIndexByte(header, '/')
	if slash < 0 || slash == len(header)-1 {
		return -1
	}
	totalStr := strings.TrimSpace(header[slash+1:])
	if totalStr == "*" {
		return -1
	}
	n, err := strconv.ParseInt(totalStr, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func cloneEntries(in []model.Entry) []model.Entry {
	if len(in) == 0 {
		return []model.Entry{}
	}
	out := make([]model.Entry, len(in))
	copy(out, in)
	return out
}

// --- XML multistatus parsing ---

type xmlMultistatus struct {
	Responses []xmlResponse `xml:"response"`
}

type xmlResponse struct {
	Href      string        `xml:"href"`
	Propstats []xmlPropstat `xml:"propstat"`
}

type xmlPropstat struct {
	Prop   xmlProp `xml:"prop"`
	Status string  `xml:"status"`
}

type xmlProp struct {
	DisplayName      string          `xml:"displayname"`
	GetContentLength string          `xml:"getcontentlength"`
	GetLastModified  string          `xml:"getlastmodified"`
	ResourceType     xmlResourceType `xml:"resourcetype"`
}

type xmlResourceType struct {
	Collection *struct{} `xml:"collection"`
}

type parsedProps struct {
	isDir         bool
	contentLength int64
	modTime       int64
}

func (r xmlResponse) mergedOKProps() parsedProps {
	var out parsedProps
	for _, ps := range r.Propstats {
		if !isPropstatOK(ps.Status) {
			continue
		}
		if ps.Prop.ResourceType.Collection != nil {
			out.isDir = true
		}
		if cl := strings.TrimSpace(ps.Prop.GetContentLength); cl != "" {
			if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n >= 0 {
				out.contentLength = n
			}
		}
		if lm := strings.TrimSpace(ps.Prop.GetLastModified); lm != "" {
			if ts := parseDAVTime(lm); ts > 0 {
				out.modTime = ts
			}
		}
	}
	return out
}

func isPropstatOK(status string) bool {
	s := strings.TrimSpace(status)
	if s == "" {
		return true
	}
	// Expect e.g. "HTTP/1.1 200 OK"
	fields := strings.Fields(s)
	if len(fields) >= 2 {
		code, err := strconv.Atoi(fields[1])
		if err == nil {
			return code >= 200 && code < 300
		}
	}
	return strings.Contains(s, " 200 ")
}

func parseMultistatus(r io.Reader) (xmlMultistatus, error) {
	var ms xmlMultistatus
	dec := xml.NewDecoder(r)
	if err := dec.Decode(&ms); err != nil {
		return ms, fmt.Errorf("webdav: decode multistatus XML: %w", err)
	}
	return ms, nil
}

func parseDAVTime(raw string) int64 {
	if t, err := http.ParseTime(raw); err == nil {
		return t.Unix()
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// --- RFC 2617 MD5 Digest Authentication ---

func parseDigestChallenge(headers []string) *digestChallenge {
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if len(trimmed) < 7 || !strings.EqualFold(trimmed[:7], "Digest ") {
			continue
		}
		params := parseDigestParams(trimmed[7:])
		nonce := params["nonce"]
		if nonce == "" {
			continue
		}
		alg := params["algorithm"]
		if alg == "" {
			alg = "MD5"
		}
		return &digestChallenge{
			realm:     params["realm"],
			nonce:     nonce,
			opaque:    params["opaque"],
			qop:       selectDigestQOP(params["qop"]),
			algorithm: alg,
		}
	}
	return nil
}

func selectDigestQOP(qopList string) string {
	if qopList == "" {
		return ""
	}
	for _, part := range strings.Split(qopList, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "auth") {
			return "auth"
		}
	}
	return ""
}

func parseDigestParams(s string) map[string]string {
	params := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[i : i+eq]))
		i += eq + 1
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		var val string
		if s[i] == '"' {
			i++
			var b strings.Builder
			for i < n && s[i] != '"' {
				if s[i] == '\\' && i+1 < n {
					i++
				}
				b.WriteByte(s[i])
				i++
			}
			if i < n && s[i] == '"' {
				i++
			}
			val = b.String()
		} else {
			comma := strings.IndexByte(s[i:], ',')
			if comma < 0 {
				val = strings.TrimSpace(s[i:])
				i = n
			} else {
				val = strings.TrimSpace(s[i : i+comma])
				i += comma + 1
			}
		}
		params[key] = val
	}
	return params
}

func (d *digestChallenge) authorize(method, uri, username, password string) (string, bool) {
	if !strings.EqualFold(d.algorithm, "MD5") && !strings.EqualFold(d.algorithm, "MD5-sess") {
		return "", false
	}

	cnonce := randomHex(8)
	ha1 := md5Hex(username + ":" + d.realm + ":" + password)
	if strings.EqualFold(d.algorithm, "MD5-sess") {
		ha1 = md5Hex(ha1 + ":" + d.nonce + ":" + cnonce)
	}
	ha2 := md5Hex(method + ":" + uri)

	var b strings.Builder
	fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s"`,
		escapeQuoted(username), escapeQuoted(d.realm), escapeQuoted(d.nonce), escapeQuoted(uri))

	if d.qop == "auth" {
		nc := d.nc.Add(1)
		ncStr := fmt.Sprintf("%08x", nc)
		resp := md5Hex(ha1 + ":" + d.nonce + ":" + ncStr + ":" + cnonce + ":auth:" + ha2)
		fmt.Fprintf(&b, `, qop=auth, nc=%s, cnonce="%s", response="%s"`, ncStr, cnonce, resp)
	} else {
		resp := md5Hex(ha1 + ":" + d.nonce + ":" + ha2)
		fmt.Fprintf(&b, `, response="%s"`, resp)
	}

	if d.algorithm != "" {
		fmt.Fprintf(&b, `, algorithm=%s`, d.algorithm)
	}
	if d.opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, escapeQuoted(d.opaque))
	}
	return b.String(), true
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func escapeQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
