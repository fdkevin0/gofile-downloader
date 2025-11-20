# gofile-downloader

Gofile.io bulk downloader rewritten in Go. Supports concurrency, resume, password-protected links, and optional interactive selection.

Inspired by and written to honor the original https://github.com/ltsdw/gofile-downloader project.

---

#### Requirements

Go 1.21 or newer.

---

#### Project Layout

- Library: `gofile` package (reusable manager/config).
- CLI: `cmd/gofile-downloader` uses the library and reads environment variables.

---

#### Usage

Install once and run:

```bash
go install github.com/fdkevin0/gofile-downloader/cmd/gofile-downloader@latest
gofile-downloader https://gofile.io/d/contentid
```

If `$GOBIN` or `$GOPATH/bin` is not in your `PATH`, add it or call the installed binary directly.

---

Single link:

```bash
go run ./cmd/gofile-downloader https://gofile.io/d/contentid
```

With password:

```bash
go run ./cmd/gofile-downloader https://gofile.io/d/contentid password
```

Batch download (one link per line, optional password after the URL):

```
https://gofile.io/d/contentid1 password1
https://gofile.io/d/contentid2
https://gofile.io/d/contentid3 password3
```

```bash
go run ./cmd/gofile-downloader my-urls.txt            # passwords per line or none
go run ./cmd/gofile-downloader my-urls.txt password   # apply one password to all
```

Build a binary:

```bash
go build -o gofile-downloader ./cmd/gofile-downloader
./gofile-downloader https://gofile.io/d/contentid
```

---

#### Environment Variables

Use the same variable names as the original script to customize behavior.

| Variable | Purpose | Default |
| --- | --- | --- |
| `GF_DOWNLOAD_DIR` | Download directory (must exist) | Current working directory |
| `GF_USERAGENT` | HTTP User-Agent | `Mozilla/5.0` |
| `GF_TOKEN` | Account token; auto-created if not provided | Auto-create |
| `GF_INTERACTIVE` | Set to `1` to enable interactive selection (single link only) | Off |
| `GF_MAX_CONCURRENT_DOWNLOADS` | Max concurrent file downloads | `5` |
| `GF_MAX_RETRIES` | Request retry count | `5` |
| `GF_TIMEOUT` | Request timeout (seconds) | `15.0` |
| `GF_CHUNK_SIZE` | Bytes read per chunk | `2097152` |

Examples (Unix):

```bash
GF_DOWNLOAD_DIR="/path/to/save" GF_INTERACTIVE="1" go run ./cmd/gofile-downloader https://gofile.io/d/contentid
```

Examples (Windows PowerShell):

```powershell
set GF_USERAGENT="my agent" && go run ./cmd/gofile-downloader https://gofile.io/d/contentid
```
