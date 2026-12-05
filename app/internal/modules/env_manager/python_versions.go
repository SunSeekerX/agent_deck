package envmgr

import (
	"cmp"
	"regexp"
	"strings"
)

// PEP 440 accepts spelling aliases and arbitrary-length numeric components.
var pythonVersionRE = regexp.MustCompile(`(?i)^v?(?:(\d+)!)?(\d+(?:\.\d+)*)(?:[-_.]?(alpha|beta|preview|pre|rc|a|b|c)[-_.]?(\d*))?(?:(?:-(\d+))|(?:[-_.]?(post|rev|r)[-_.]?(\d*)))?(?:[-_.]?(dev)[-_.]?(\d*))?(?:\+([a-z0-9]+(?:[-_.][a-z0-9]+)*))?$`)

type pythonVersion struct {
	epoch, preNum, postNum, devNum string
	release, local                 []string
	preRank                        int
	post, dev                      bool
}

func parsePythonVersion(raw string) (pythonVersion, bool) {
	m := pythonVersionRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return pythonVersion{}, false
	}
	v := pythonVersion{epoch: m[1], release: strings.Split(m[2], "."), preRank: 3, preNum: m[4], post: m[5] != "" || m[6] != "", postNum: m[7], dev: m[8] != "", devNum: m[9]}
	if m[5] != "" {
		v.postNum = m[5]
	}
	switch strings.ToLower(m[3]) {
	case "a", "alpha":
		v.preRank = 0
	case "b", "beta":
		v.preRank = 1
	case "c", "rc", "pre", "preview":
		v.preRank = 2
	default:
		if v.dev && !v.post {
			v.preRank = -1
		}
	}
	if m[10] != "" {
		v.local = strings.FieldsFunc(strings.ToLower(m[10]), func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	}
	return v, true
}

func compareVersionNumber(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if n := cmp.Compare(len(a), len(b)); n != 0 {
		return n
	}
	return strings.Compare(a, b)
}

func comparePythonVersions(current, latest string) (int, bool) {
	a, okA := parsePythonVersion(current)
	b, okB := parsePythonVersion(latest)
	if !okA || !okB {
		return 0, false
	}
	if n := compareVersionNumber(a.epoch, b.epoch); n != 0 {
		return n, true
	}
	for i := 0; i < max(len(a.release), len(b.release)); i++ {
		av, bv := "0", "0"
		if i < len(a.release) {
			av = a.release[i]
		}
		if i < len(b.release) {
			bv = b.release[i]
		}
		if n := compareVersionNumber(av, bv); n != 0 {
			return n, true
		}
	}
	if n := cmp.Compare(a.preRank, b.preRank); n != 0 {
		return n, true
	}
	if n := compareVersionNumber(a.preNum, b.preNum); n != 0 {
		return n, true
	}
	if a.post != b.post {
		if a.post {
			return 1, true
		}
		return -1, true
	}
	if n := compareVersionNumber(a.postNum, b.postNum); n != 0 {
		return n, true
	}
	if a.dev != b.dev {
		if a.dev {
			return -1, true
		}
		return 1, true
	}
	if n := compareVersionNumber(a.devNum, b.devNum); n != 0 {
		return n, true
	}
	for i := 0; i < min(len(a.local), len(b.local)); i++ {
		av, bv := a.local[i], b.local[i]
		an, bn := isDecimalVersionPart(av), isDecimalVersionPart(bv)
		if an != bn {
			if an {
				return 1, true
			}
			return -1, true
		}
		n := strings.Compare(av, bv)
		if an {
			n = compareVersionNumber(av, bv)
		}
		if n != 0 {
			return n, true
		}
	}
	return cmp.Compare(len(a.local), len(b.local)), true
}

func isDecimalVersionPart(v string) bool {
	return v != "" && strings.IndexFunc(v, func(r rune) bool { return r < '0' || r > '9' }) < 0
}
