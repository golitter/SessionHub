package httpapi

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxTurnFiles  = 8
	maxTurnPaths  = 32
	maxPathLength = 2048
)

// Consume an entire Markdown reference even when it is an external URL:
// its label must never become a separate local file reference.
var outputMarkup = regexp.MustCompile(`!?\[[^\]\r\n]*\]\(([^\r\n)]*)\)|` + "`([^`\\r\\n]+)`")

func outputPaths(text string) []string {
	if len(text) > 64<<10 {
		text = text[:64<<10]
	}
	if !strings.Contains(text, ".") {
		return nil
	}
	var paths []string
	add := func(path string) {
		if len(paths) == maxTurnPaths || len(path) > maxPathLength {
			return
		}
		path = strings.TrimSpace(path)
		path, _, _ = strings.Cut(path, "#")
		decoded, err := url.PathUnescape(path)
		if err != nil || !utf8.ValidString(decoded) || strings.ContainsAny(decoded, "?#%") || strings.Contains(decoded, "://") || outputKind(decoded) == "" {
			return
		}
		paths = append(paths, decoded)
	}
	plain := func(block string) {
		for _, word := range strings.FieldsFunc(block, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("，。；！？、：（）【】《》“”‘’<>()[]\"'|,`", r)
		}) {
			if len(paths) == maxTurnPaths {
				return
			}
			// Bare prose needs an explicit path; a filename alone must be in
			// backticks or a link destination.
			if strings.ContainsAny(word, "/\\") {
				add(strings.TrimRight(word, ".;!"))
			}
		}
	}
	start := 0
	matches := outputMarkup.FindAllStringSubmatchIndex(text, 64)
	for _, m := range matches {
		plain(text[start:m[0]])
		if len(paths) == maxTurnPaths {
			return paths
		}
		if m[4] >= 0 {
			add(text[m[4]:m[5]])
		} else if text[m[0]] != '!' {
			destination := strings.TrimSpace(text[m[2]:m[3]])
			if strings.HasPrefix(destination, "<") && strings.HasSuffix(destination, ">") {
				destination = destination[1 : len(destination)-1]
			} else if path, _, hasTitle := strings.Cut(destination, " \""); hasTitle {
				destination = path
			}
			add(destination)
		}
		start = m[1]
	}
	if len(matches) < 64 {
		plain(text[start:])
	}
	return paths
}

func outputKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return "markdown"
	case ".pdf":
		return "pdf"
	case ".txt", ".csv", ".tsv", ".rst":
		return "text"
	case ".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".html", ".css", ".scss", ".vue", ".rs", ".java", ".kt", ".php", ".rb", ".swift", ".c", ".h", ".cpp", ".cc", ".hpp", ".cs", ".sql", ".sh", ".bash", ".ps1", ".r", ".lua", ".dart", ".scala", ".toml", ".json", ".yaml", ".yml", ".xml":
		return "code"
	}
	return ""
}

var sensitiveOutput = regexp.MustCompile(`(?i)(secret|password|passwd|credential|token|cookie|authorization|oauth|api[-_]?key|private[-_]?key|id[-_]?(rsa|dsa|ecdsa|ed25519)|密码|密钥|私钥|令牌|凭据|(^|[._ -])(auth|env|key|keys|config|settings|kubeconfig|netrc|login|sessionhub|private|cert|pem|pfx|p12|kdbx|ssh)([._ -]|$))`)

func relativeOutput(root, raw string) string {
	path := filepath.FromSlash(raw)
	if strings.HasPrefix(path, "."+string(filepath.Separator)) {
		path = path[2:]
	}
	// Never clean traversal away, including for an absolute path that
	// appears to end up inside this project.
	if path == "" || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return ""
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(comparablePath(root), path)
		if err != nil {
			return ""
		}
		path = rel
	}
	if !filepath.IsLocal(path) || strings.ContainsAny(filepath.ToSlash(path), "\\:~") || strings.Count(filepath.ToSlash(path), "/") > 24 {
		return ""
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "" || part[0] == '.' || len(part) > 255 || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") ||
			sensitiveOutput.MatchString(part) || strings.IndexFunc(part, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return ""
		}
	}
	return path
}
