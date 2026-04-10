package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	radix "github.com/armon/go-radix"
	fsnotify "github.com/fsnotify/fsnotify"
)

// default404Page is used when no custom 404 file is supplied.
const default404Page = `<!DOCTYPE html>
<html><head><title>Not Found</title></head>
<body><h1>404 – Not Found</h1></body></html>`

// redirectTarget holds the parsed target URL and a set of protected keys
// (keys prefixed with ! in the mapping file).
type redirectTarget struct {
	url       *url.URL            // cleaned URL (no leading !)
	protected map[string]struct{} // e.g. {"param2": {}}
}

var (
	// The current radix tree holding all path → target mappings.
	trieVal atomic.Value // *radix.Tree

	// Cached 404 page bytes; always non‑nil after startup.
	pageVal atomic.Value // []byte
)

// ---------------------------------------------------------------------------
// Parsing & merging helpers
// ---------------------------------------------------------------------------

// parseTarget parses the raw target string, removes leading ! from query keys,
// and records which keys should be protected.
func parseTarget(raw string) (*redirectTarget, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", raw, err)
	}

	// Parse the query part
	qVals, _ := url.ParseQuery(u.RawQuery)

	protected := make(map[string]struct{})
	newQ := url.Values{}
	for k, vals := range qVals {
		if strings.HasPrefix(k, "!") {
			stripped := strings.TrimPrefix(k, "!")
			protected[stripped] = struct{}{}
			newQ[stripped] = vals
		} else {
			newQ[k] = vals
		}
	}

	u.RawQuery = newQ.Encode()
	return &redirectTarget{url: u, protected: protected}, nil
}

// mergeWithProtected merges the incoming request query into target,
// respecting the protected keys (those prefixed with ! in the mapping).
func mergeWithProtected(target *url.URL, incoming url.Values, protected map[string]struct{}) {
	tgtVals := target.Query()
	for k, vals := range incoming {
		if _, isProt := protected[k]; !isProt && len(vals) > 0 {
			// Strategy A: incoming overrides (take the first value)
			tgtVals.Set(k, vals[0])
		}
	}
	target.RawQuery = tgtVals.Encode()
}

// ---------------------------------------------------------------------------
// File loaders
// ---------------------------------------------------------------------------

// loadRedirects reads the mapping file and builds a radix tree.
// Each line is "source target" – whitespace separated.
func loadRedirects(filePath string) (*radix.Tree, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", filePath, err)
	}
	defer f.Close()

	tree := radix.New()
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		txt := strings.TrimSpace(scanner.Text())
		if txt == "" || strings.HasPrefix(txt, "#") {
			continue // skip comments/blank lines
		}
		fields := strings.Fields(txt)
		if len(fields) != 2 {
			log.Printf("[WARN] invalid mapping on line %d: %q", lineNo, txt)
			continue
		}

		srcPath := fields[0]
		targetStr := fields[1]

		rt, err := parseTarget(targetStr)
		if err != nil {
			log.Printf("[WARN] failed to parse target on line %d: %v", lineNo, err)
			continue
		}
		tree.Insert(srcPath, rt)
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan error: %w", err)
	}
	return tree, nil
}

// load404Page reads the entire file into memory.
func load404Page(filePath string) ([]byte, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read 404 page %q: %w", filePath, err)
	}
	return data, nil
}

// ---------------------------------------------------------------------------
// File watchers
// ---------------------------------------------------------------------------

// watchFile sets up an fsnotify watcher on a single file. On each write/create event,
// it runs the supplied reload function (which should update the atomic store).
func watchFile(ctx context.Context, path string, reload func() error) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("new watcher: %w", err)
	}
	defer w.Close()

	if err = w.Add(path); err != nil {
		return fmt.Errorf("watcher add %q: %w", path, err)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create) != 0 {
				if err := reload(); err != nil {
					log.Printf("[WARN] failed to reload %q: %v", path, err)
				} else {
					log.Printf("[INFO] reloaded %q", path)
				}
			}
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			log.Printf("[ERROR] watcher error on %q: %v", path, err)
		}
	}
}

// ---------------------------------------------------------------------------
// HTTP handler
// ---------------------------------------------------------------------------

func redirectHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tree := trieVal.Load().(*radix.Tree)
		pageBytes := pageVal.Load().([]byte)

		if _, val, ok := tree.LongestPrefix(r.URL.Path); ok {
			rt := val.(*redirectTarget)

			targetURL, _ := url.Parse(rt.url.String()) // clone
			mergeWithProtected(targetURL, r.URL.Query(), rt.protected)
			http.Redirect(w, r, targetURL.String(), http.StatusMovedPermanently)
			return
		}

		w.WriteHeader(http.StatusNotFound)
		if len(pageBytes) > 0 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(pageBytes)
		} else {
			http.NotFound(w, r)
		}
	}
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

func main() {
	mapPath := flag.String("map", "", "path to mapping file (optional)")
	pagePath := flag.String("404", "", "path to custom 404 page (optional)")
	addr := flag.String("addr", ":8080", "listen address")
	flag.Parse()

	// Initial load of mapping file (if provided)
	if *mapPath == "" {
		trieVal.Store(radix.New()) // empty tree
	} else {
		tree, err := loadRedirects(*mapPath)
		if err != nil {
			log.Fatalf("[FATAL] failed to load mapping: %v", err)
		}
		trieVal.Store(tree)

		// Start watcher for the mapping file
		go func() {
			if err := watchFile(context.Background(), *mapPath, func() error {
				newTree, err := loadRedirects(*mapPath)
				if err != nil {
					return err
				}
				trieVal.Store(newTree)
				return nil
			}); err != nil {
				log.Printf("[ERROR] mapping file watcher terminated: %v", err)
			}
		}()
	}

	// Initial load of 404 page (or default)
	if *pagePath == "" {
		pageVal.Store([]byte(default404Page))
	} else {
		data, err := load404Page(*pagePath)
		if err != nil {
			log.Printf("[WARN] failed to load 404 file %q: %v; using default", *pagePath, err)
			pageVal.Store([]byte(default404Page))
		} else {
			pageVal.Store(data)
		}

		// Start watcher for the 404 page
		go func() {
			if err := watchFile(context.Background(), *pagePath, func() error {
				data, err := load404Page(*pagePath)
				if err != nil {
					return err
				}
				pageVal.Store(data)
				return nil
			}); err != nil {
				log.Printf("[ERROR] 404 file watcher terminated: %v", err)
			}
		}()
	}

	// Context for graceful shutdown
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// HTTP server
	srv := &http.Server{Addr: *addr, Handler: redirectHandler()}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[FATAL] ListenAndServe error: %v", err)
		}
	}()
	log.Printf("[INFO] Server listening on %s", *addr)

	// Wait for shutdown signal
	<-ctx.Done()
	log.Println("[INFO] Shutting down...")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("[WARN] Server Shutdown error: %v", err)
	}

	log.Println("[INFO] Exit")
}
