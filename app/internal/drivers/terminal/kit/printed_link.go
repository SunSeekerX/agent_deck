package termkit

import (
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// PrintedURLAt returns the opening target and the half-open range of printed
// cells. A synthesized scheme never becomes part of the selection.
func PrintedURLAt(text []rune, cols []int, col int) (target string, start, end int) {
	if len(text) != len(cols) || len(text) == 0 {
		return "", 0, 0
	}
	i := sort.Search(len(cols), func(i int) bool { return cols[i] > col }) - 1
	if i < 0 || linkDelimiter(text[i]) {
		return "", 0, 0
	}
	if col != cols[i] && (i+1 == len(cols) || col != cols[i]+1) {
		return "", 0, 0
	}
	a, b := i, i+1
	for a > 0 && !linkDelimiter(text[a-1]) {
		a--
	}
	for b < len(text) && !linkDelimiter(text[b]) {
		b++
	}
	token := string(text[a:b])
	raw, skip, explicit := printedAddress(token)
	a += utf8.RuneCountInString(token[:skip])
	b = a + utf8.RuneCountInString(raw)
	if i < a || i >= b {
		return "", 0, 0
	}
	if explicit {
		target = raw
	} else {
		target = bareWebURL(raw)
	}
	if target == "" {
		return "", 0, 0
	}
	end = cols[b-1] + 1
	if b < len(cols) && cols[b] == end+1 {
		end++
	}
	return target, cols[a], end
}

func linkDelimiter(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) ||
		strings.ContainsRune("\"'<>\x60‘’“”，。；：！？、（）【】《》「」『』", r)
}

var printedScheme = regexp.MustCompile("(?i)^(?:(?:https?|ftp|file)://|mailto:)")

// Keep quoted and parenthesized addresses separate from prose, including
// option values and Markdown destinations. Never search inside a file path,
// an email address or an existing URL for a second, bare domain.
func printedAddress(token string) (raw string, skip int, explicit bool) {
	raw = strings.TrimLeft(token, "({*")
	if j := strings.IndexAny(raw, "=(/\\@?#:"); j > 0 {
		switch raw[j] {
		case '=', '(':
			raw = strings.TrimLeft(raw[j+1:], "({")
		case ':':
			// Loggers often print URL:https://... without a space.
			if printedScheme.MatchString(raw[j+1:]) {
				raw = raw[j+1:]
			}
		}
	}
	if strings.HasPrefix(raw, "[") {
		if label, _, ok := strings.Cut(raw, "]"); ok && !strings.Contains(label, ":") {
			raw = raw[1:]
		}
	}
	// Strip introductory prose only before a scheme. A Unicode label is
	// part of the hostname and must reach the IDN check unchanged.
	candidate := strings.TrimLeftFunc(raw, func(r rune) bool { return r > unicode.MaxASCII && unicode.IsLetter(r) })
	prefix := printedScheme.FindString(candidate)
	explicit = prefix != ""
	if explicit {
		raw = candidate
	}
	skip = len(token) - len(raw)
	// Keep prose after an ASCII path out of the URL, while retaining
	// Unicode path segments and query values such as /文档?q=终端.
	if j := strings.IndexAny(raw[len(prefix):], "/?#"); j >= 0 {
		tail := len(prefix) + j
		if i := strings.IndexFunc(raw[tail:], func(r rune) bool { return r > unicode.MaxASCII }); i > 0 && !strings.ContainsRune("/?#=&", rune(raw[tail+i-1])) {
			raw = raw[:tail+i]
		}
	}
	raw = TrimPrintedLink(raw)
	if len(raw) <= len(prefix) {
		return "", 0, false
	}
	return raw, skip, explicit
}

// TrimPrintedLink removes prose punctuation and unmatched closing brackets.
// Balanced delimiters in the link (including an IPv6 host) belong to it.
func TrimPrintedLink(s string) string {
	var depth [3]int
	for i, r := range s {
		if k := strings.IndexRune("([{", r); k >= 0 {
			depth[k]++
		} else if k := strings.IndexRune(")]}", r); k >= 0 {
			if depth[k] == 0 {
				s = s[:i]
				break
			}
			depth[k]--
		}
	}
	return strings.TrimRight(s, ".,;:!?")
}

func bareWebURL(raw string) string {
	authority, _, _ := strings.Cut(raw, "/")
	if !strings.ContainsAny(authority, ".:") && !strings.EqualFold(authority, "localhost") {
		return ""
	}
	if strings.ContainsRune(raw, '\\') {
		return ""
	}
	u, err := url.Parse("//" + raw)
	if err != nil || u.User != nil || u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return ""
		}
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	if strings.HasPrefix(u.Host, "[") && ip == nil {
		return ""
	}
	local := host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil
	if ip == nil && host != "localhost" && !printedDomain(host) {
		return ""
	}
	if port == "80" || local && port != "443" {
		return "http://" + raw
	}
	return "https://" + raw
}

func printedDomain(host string) bool {
	if !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || len(ascii) > 253 {
		return false
	}
	for _, label := range strings.Split(ascii, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
	}
	tld := ascii[strings.LastIndexByte(ascii, '.')+1:]
	// Common source and archive extensions that also happen to be TLDs.
	// An explicit scheme is always unambiguous.
	switch tld {
	case "md", "py", "sh", "rs", "pl", "java", "zip", "mov":
		return false
	case "test", "local", "localhost":
		return true
	}
	_, known := publicsuffix.PublicSuffix(tld)
	return known
}
