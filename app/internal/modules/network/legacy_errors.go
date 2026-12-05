package netcheck

import (
	"strings"
	"sync"

	"agent_deck/internal/kit/i18n"
)

type legacyProxyErrorTemplate struct {
	code, key, param, prefix, suffix string
	withCause                        bool
}

var legacyProxyErrors = sync.OnceValues(func() ([]legacyProxyErrorTemplate, map[string]string) {
	var templates []legacyProxyErrorTemplate
	kinds := make(map[string]string)
	for _, loc := range i18n.SupportedLocales {
		b := i18n.BundleFor(loc.Tag)
		for _, spec := range []struct {
			code, key, param string
			withCause        bool
		}{
			{"proxy_config", "t_err_net_invalid_custom_proxy", "", false},
			{"proxy_init", "t_err_net_proxy_parse_failed", "proxy", false},
			{"proxy_init", "t_err_net_unsupported_proxy_scheme", "scheme", false},
			{"proxy_init", "t_err_net_socks5_init_failed", "", true},
		} {
			value, ok := b.Raw(spec.key)
			if !ok || value == "" {
				continue
			}
			prefix, suffix := value, ""
			if spec.param != "" {
				var found bool
				prefix, suffix, found = strings.Cut(value, "{"+spec.param+"}")
				if !found {
					continue
				}
			}
			templates = append(templates, legacyProxyErrorTemplate{
				code: spec.code, key: spec.key, param: spec.param,
				prefix: prefix, suffix: suffix, withCause: spec.withCause,
			})
		}
		for _, code := range []string{"proxy_config", "proxy_init"} {
			for _, prefix := range []string{"t_net_err_", "t_network_err_"} {
				if value, ok := b.Raw(prefix + code); ok && value != "" {
					kinds[strings.TrimSpace(value)] = code
				}
			}
		}
	}
	return templates, kinds
})

// normalizeLegacyProxyError 仅将已知旧版文案还原为结构化元数据，不改写快照或猜测未知错误。
func normalizeLegacyProxyError(r ProbeResult) ProbeResult {
	if r.ErrorDetailKey != "" || r.Reachable || r.Status == StatusPending || r.Status == StatusRunning {
		return r
	}
	switch strings.TrimSpace(r.ErrorCode) {
	case "", "config", "proxy", "proxy_config", "proxy_init":
	default:
		return r
	}
	templates, kinds := legacyProxyErrors()
	detail := strings.TrimSpace(RedactEmbeddedCredentials(r.ErrorDetail))
	for _, tmpl := range templates {
		var args map[string]string
		cause := ""
		if tmpl.param == "" {
			if detail != tmpl.prefix {
				var found bool
				cause, found = strings.CutPrefix(detail, tmpl.prefix+": ")
				if !tmpl.withCause || !found {
					continue
				}
			}
		} else {
			value, found := strings.CutPrefix(detail, tmpl.prefix)
			if !found || !strings.HasSuffix(value, tmpl.suffix) {
				continue
			}
			value = strings.TrimSuffix(value, tmpl.suffix)
			if tmpl.param == "proxy" {
				value = RedactProxyURL(value)
			}
			args = map[string]string{tmpl.param: value}
		}
		r.ErrorCode = tmpl.code
		r.ErrorDetailKey = tmpl.key
		r.ErrorDetailArgs = args
		if cause != "" {
			r.ErrorCause = cause
		}
		return r
	}
	// 旧 config 同时承载请求构造错误和代理配置错误，只按完整类别文案消除歧义。
	for _, label := range []string{r.ErrorKind, r.StatusLabel} {
		if code, ok := kinds[strings.TrimSpace(label)]; ok {
			r.ErrorCode = code
			break
		}
	}
	return r
}
