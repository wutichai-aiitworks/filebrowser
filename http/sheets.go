package fbhttp

// Spreadsheet editor support. See docs/features/spreadsheets.md.
//
// The editor (Univer + ExcelJS) runs entirely in the browser: the server never
// parses workbook bytes, so there is no server-side zip/XML attack surface.
// The backend only contributes:
//   - operator flags (FB_SHEETS_*) injected into window.FileBrowser,
//   - a stable ETag on raw reads and saves,
//   - optimistic concurrency on PUT /api/resources via If-Match → 412.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	envSheetsEnable   = "FB_SHEETS_ENABLE"
	envSheetsMaxBytes = "FB_SHEETS_MAX_BYTES"

	defaultSheetsMaxBytes int64 = 20 << 20  // 20 MiB
	maxSheetsMaxBytes     int64 = 200 << 20 // hard ceiling; the browser holds the whole workbook
)

type sheetsConfig struct {
	Enabled  bool
	MaxBytes int64
}

var (
	sheetsCfgOnce sync.Once
	sheetsCfg     sheetsConfig
)

// sheetsConfigFromEnv reads the operator configuration once per process.
func sheetsConfigFromEnv() sheetsConfig {
	sheetsCfgOnce.Do(func() { sheetsCfg = parseSheetsConfig(os.Getenv) })
	return sheetsCfg
}

func parseSheetsConfig(getenv func(string) string) sheetsConfig {
	cfg := sheetsConfig{MaxBytes: defaultSheetsMaxBytes}
	cfg.Enabled, _ = strconv.ParseBool(strings.TrimSpace(getenv(envSheetsEnable)))
	if v := strings.TrimSpace(getenv(envSheetsMaxBytes)); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.MaxBytes = min(n, maxSheetsMaxBytes)
		}
	}
	return cfg
}

// fileETag is the strong validator used for raw reads and saves. It must stay
// identical everywhere a client may later send it back in If-Match.
func fileETag(modTime time.Time, size int64) string {
	return fmt.Sprintf(`"%x%x"`, modTime.UnixNano(), size)
}

// etagMatches implements the If-Match comparison (RFC 9110 §13.1.1) for the
// single strong validator we issue. "*" matches any existing file.
func etagMatches(ifMatch, current string) bool {
	for _, candidate := range strings.Split(ifMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == current {
			return true
		}
	}
	return false
}

// saveLocks serialises conditional saves per path, so the If-Match check and the
// write cannot interleave with another conditional save of the same file.
var saveLocks sync.Map // path → *sync.Mutex

func lockSavePath(p string) func() {
	m, _ := saveLocks.LoadOrStore(p, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
