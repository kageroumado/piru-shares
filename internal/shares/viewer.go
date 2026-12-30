package shares

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/kageroumado/piru-shares/wire"
)

// viewer is the static page that opens a share, held in memory: index.html for /s/ and
// /s/{id}, and each file under assets/ for /s/assets/{file}. The page reads the id from its
// address and the key from the fragment, which never reaches this server.
type viewer struct {
	index  *page
	assets map[string]*page // by path below assets/, as it appears in a URL
}

// page is one file as it is served.
type page struct {
	body         []byte
	contentType  string
	etag         string
	cacheControl string
}

// contentTypes are the media types of the viewer's files, by extension. The table is fixed so a
// file is served the same on every host; a file of another kind is application/octet-stream.
var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".webp":        "image/webp",
	".avif":        "image/avif",
	".ico":         "image/x-icon",
	".woff2":       "font/woff2",
	".txt":         "text/plain; charset=utf-8",
}

const indexName, assetsDir = "index.html", "assets"

// loadViewer reads index.html and everything under assets/ from fsys. A file or folder whose
// name starts with a dot is left out, as the ones a desktop leaves behind are. Any other name
// that could not be written in a URL as it is, without percent-encoding, is an error: the file
// could never be asked for.
func loadViewer(fsys fs.FS) (*viewer, error) {
	index, err := loadPage(fsys, indexName)
	if err != nil {
		return nil, fmt.Errorf("shares: viewer: %w", err)
	}
	// The page is never kept, so Back fetches it again, and a tab restored from the back-forward
	// cache asks for its blob again: a deleted link shows as gone either way.
	index.cacheControl = "no-store"
	v := &viewer{index: index, assets: map[string]*page{}}
	err = fs.WalkDir(fsys, assetsDir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			// A viewer without an assets folder is one page.
			if name == assetsDir && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(name, assetsDir+"/")
		if !servableName(rel) {
			return fmt.Errorf("%q cannot be served: a name is letters, digits, '.', '-' and '_' between slashes, and does not start with '-'", name)
		}
		p, err := loadPage(fsys, name)
		if err != nil {
			return err
		}
		v.assets[rel] = p
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("shares: viewer: %w", err)
	}
	return v, nil
}

func loadPage(fsys fs.FS, name string) (*page, error) {
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	contentType, ok := contentTypes[strings.ToLower(path.Ext(name))]
	if !ok {
		contentType = "application/octet-stream"
	}
	sum := sha256.Sum256(body)
	return &page{body: body, contentType: contentType, etag: `"` + wire.Encode(sum[:12]) + `"`, cacheControl: "no-cache"}, nil
}

// servableName reports whether every segment of a path below assets/ is made of characters a
// URL carries unescaped and starts with a letter, a digit or an underscore.
func servableName(rel string) bool {
	if rel == "" || len(rel) > 200 {
		return false
	}
	for _, segment := range strings.Split(rel, "/") {
		if segment == "" || segment[0] == '.' || segment[0] == '-' {
			return false
		}
		for i := 0; i < len(segment); i++ {
			c := segment[i]
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

// find returns the page for a request path under /s/, as it was sent: the index for /s/ and
// for /s/ followed by exactly an id, a file for /s/assets/ followed by its name.
func (v *viewer) find(requestPath string) (*page, bool) {
	if name, ok := strings.CutPrefix(requestPath, assetsPrefix); ok {
		p, ok := v.assets[name]
		return p, ok
	}
	rest := strings.TrimPrefix(requestPath, viewerPrefix)
	if rest == "" || wire.ValidID(rest) {
		return v.index, true
	}
	return nil, false
}

// serve answers with the file, or 304 when If-None-Match names its entity tag. A browser keeps
// an asset and asks each time whether it is current (no-cache), so a new release's viewer is the
// one that opens a link.
func (p *page) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", p.cacheControl)
	h.Set("ETag", p.etag)
	if etagMatches(r.Header.Values("If-None-Match"), p.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", p.contentType)
	h.Set("Content-Length", strconv.Itoa(len(p.body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(p.body)
}
