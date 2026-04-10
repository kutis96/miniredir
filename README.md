# MiniRedir

[![Go](https://github.com/kutis96/miniredir/actions/workflows/go.yml/badge.svg)](https://github.com/kutis96/miniredir/actions/workflows/go.yml)

MiniRedir is a lightweight, high‑performance HTTP redirector written in Go that:
- Loads path → URL mappings from a plain text file.
- Serves an optional custom 404 page.
- Reloads both files on the fly with `fsnotify`.
- Uses lock‑free lookups via `atomic.Value` for maximum throughput.
- Merges client query strings into target URLs, with support for *protected* parameters.

---

## Features

| Feature | Description |
|---------|-------------|
| **Fast redirects** | Built on Go’s `net/http` and a radix tree for O(1) lookups. |
| **Live reload** | Separate watchers for the mapping and 404 files; atomic swaps on successful load. |
| **Query merging** | Incoming query parameters override target values unless they are protected (`!`). |
| **Graceful shutdown** | Handles SIGINT/SIGTERM, letting in‑flight requests finish. |
| **Minimal dependencies** | Only `fsnotify` and `go-radix`. |

---

## Installation

```bash
# Clone the repo
git clone https://github.com/kutis96/miniredir.git
cd miniredir

# Fetch dependencies
go mod tidy

# Build binary
go build -o miniredir .
```

Alternatively, run directly:

```bash
go run . -map=redirects.txt -404=404.html -addr=:8080
```

---

## Usage

| Flag | Description |
|------|-------------|
| `-map`  | Path to the mapping file (optional). If omitted, starts with an empty map. |
| `-404`  | Path to a custom 404 HTML page (optional). If omitted, uses a built‑in default. |
| `-addr` | Address to listen on (default `:8080`). |

### Mapping File Format

Each non‑blank, non‑comment line contains **source path** and **target URL**, separated by whitespace:

```
# Example mapping.txt
/foo https://example.com/page?param1=stuff&!param2=prioritized-original
/blog/* https://blog.example.com/
```

- Lines starting with `#` are comments.
- A trailing `*` denotes a prefix rule (e.g., `/blog/*` matches `/blog/a`, `/blog/b`).
- Parameters prefixed with `!` in the target URL are **protected**: client query values for those keys are ignored.

### 404 Page

If you provide a custom file via `-404`, its contents will be served verbatim on unmatched paths.  
Otherwise, the server returns:

```html
<!DOCTYPE html>
<html><head><title>Not Found</title></head>
<body><h1>404 – Not Found</h1></body></html>
```

---

## Query Parameter Merging

When a request matches a mapping rule, MiniRedir constructs the final redirect URL by **merging** the target’s query string with the client’s query parameters:

| Rule | How it behaves |
|------|----------------|
| **Unprotected key** | The value from the client *overrides* the target’s value. |
| **Protected key (`!key`)** | The target’s value is preserved; any client value for that key is ignored. |
| **Key present only in target** | Kept as‑is. |
| **Key present only in client** | Appended to the final URL. |

### Simplified Examples

1. **Protected parameter**

   Mapping line:

   ```
   /foo https://example.com/page?param1=stuff&!param2=prioritized-original
   ```

   Request: `GET /foo?param1=user`

   Resulting redirect (301):

   ```
   https://example.com/page?param1=user&param2=prioritized-original
   ```

   *Notice*: `param2` keeps the target value even though it was omitted from the request.

2. **Unprotected override**

   Mapping line:

   ```
   /bar https://example.com/bar?x=old
   ```

   Request: `GET /bar?y=new`

   Resulting redirect:

   ```
   https://example.com/bar?x=old&y=new
   ```

3. **Both target and client provide the same key**

   Mapping line:

   ```
   /baz https://example.com/baz?foo=target
   ```

   Request: `GET /baz?foo=client`

   Resulting redirect:

   ```
   https://example.com/baz?foo=client
   ```

4. **Target without query, client supplies one**

   Mapping line:

   ```
   /simple https://example.com/simple
   ```

   Request: `GET /simple?a=1&b=2`

   Resulting redirect:

   ```
   https://example.com/simple?a=1&b=2
   ```

---

## Example

Create `redirects.txt`:

```
/foo https://example.com/page?param1=stuff&!param2=prioritized-original
/blog/* https://blog.example.com/
```

Run the server:

```bash
./miniredir -map=redirects.txt -addr=:8080
```

Now:
- `GET /foo?param1=user` → 301 to `https://example.com/page?param1=user&param2=prioritized-original`
- `GET /blog/post1` → 301 to `https://blog.example.com/`
- `GET /unknown` → 404 page.

---

## Running Tests

```bash
go test ./...
```

The tests cover parsing of target URLs, protected parameter handling, query merging logic, mapping file loading, and HTTP handler behaviour for redirects and 404 responses.

---

## Attribution

Generated with **openai/gpt-oss-20b**.
