package files

import (
	"cmp"
	"io"
	"net/http"
	"os"
	"strings"
)

// addressLog is a transport that keeps the address of every request, redirects included.
type addressLog struct {
	next http.RoundTripper
	urls []string
}

func (l *addressLog) RoundTrip(req *http.Request) (*http.Response, error) {
	l.urls = append(l.urls, req.URL.String())
	return l.next.RoundTrip(req)
}

// IsURL checks if a path is a URL (starts with http:// or https://).
func IsURL(path string) bool {
	return strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://")
}

// GetFileContentsFromURL fetches file contents from a URL.
func GetFileContentsFromURL(client *http.Client, url string) ([]byte, string, error) {
	if client == nil {
		client = http.DefaultClient
	}

	resp, err := client.Get(url)
	if err != nil {
		return nil, "", err
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, "", ErrGettingFileFromURL
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	content, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}

	return content, contentType, nil
}

// ReadFileOrURL reads content from either a local file path or a URL.
// If the path starts with http:// or https://, it fetches from the URL.
// Otherwise, it reads from the local file system.
// Returns the file contents and an error if any.
func ReadFileOrURL(path string) ([]byte, error) {
	content, _, err := ReadWithAddresses(path)
	return content, err
}

// ReadWithAddresses is ReadFileOrURL that also returns the URLs the content came through: path and
// each one it was redirected to. A local file has none.
func ReadWithAddresses(path string) ([]byte, []string, error) {
	if !IsURL(path) {
		content, err := os.ReadFile(path)
		return content, nil, err
	}

	client := *http.DefaultClient
	log := &addressLog{next: cmp.Or(client.Transport, http.DefaultTransport)}
	client.Transport = log
	content, _, err := GetFileContentsFromURL(&client, path)
	return content, log.urls, err
}
