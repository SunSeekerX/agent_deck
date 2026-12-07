//go:build mygo_noinspector

package devnet

import (
	"context"
	"net/http"
)

func Enable(bool)                                   {}
func IsEnabled() bool                               { return false }
func SetRecording(bool)                             {}
func IsRecording() bool                             { return false }
func InstallDefaultTransport()                      {}
func Snapshot() []Entry                                            { return nil }
func Get(uint64) (Entry, bool)                                     { return Entry{}, false }
func StatsSummary() Stats                                          { return Stats{} }
func Version() uint64                                              { return 0 }
func Clear()                                                       {}
func Subscribe(func()) func()                                      { return func() {} }
func PrettyBody(body, _ string) string                             { return body }
func SanitizeURL(rawURL string, _ bool) string                     { return rawURL }
func SanitizeBody(body, _ string, _ bool) string                   { return body }
func FormatProxyRoute(_, _ string, _ bool) string                  { return "" }
func FormatCurl(Entry, bool) string                                { return "" }
func FormatForAI(Entry, bool) string                               { return "" }
func FormatDetailTab(_ Entry, _ int, _ bool, empty string) string  { return empty }
func MaskHeaderValue(_, val string) string          { return val }
func IsSensitiveHeader(string) bool                 { return false }
func FormatBytes(int64) string                      { return "0 B" }
func Replay(context.Context, Entry) (uint64, error) { return 0, nil }

// WrapTransport 在正式发布版（mygo_noinspector）下零开销直通原始 RoundTripper
func WrapTransport(_ string, base http.RoundTripper, _ ...CaptureOptions) http.RoundTripper {
	return base
}
