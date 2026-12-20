package imagebuild

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// BaseHosts reads the registry hosts a Dockerfile names (ADR-038 A1 3.2: "a build step that needs a host outside the list fails and says which host"): every FROM image,
// every `COPY --from=<image>` and `RUN --mount=...from=<image>`, and the host of every `ADD <url>`; plus the images and feature references of the devcontainer (extra).
// It is a pre-flight over what the file NAMES; a RUN step's own network use is the proxy's to refuse (UNVERIFIED). A reference that cannot be resolved to a host without
// running the build (a variable, an unparsable reference) is refused, never skipped. Tag-only base images are returned as residuals (3.7: the build follows the tag once).
func BaseHosts(dockerfile []byte, extra []string) (hosts, residuals []string, err error) {
	for _, c := range dockerfile {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' || c == 0x7f {
			return nil, nil, fmt.Errorf("%w: the Dockerfile holds a control character", ErrEgress)
		}
	}
	set := map[string]bool{}
	res := map[string]bool{}
	stages := map[string]bool{}
	nStage := 0
	addRef := func(ref string, forFrom bool) error {
		h, tagOnly, e := refHost(ref)
		if e != nil {
			return e
		}
		set[h] = true
		if tagOnly && forFrom {
			res["tag-only base image "+clip(ref)] = true
		}
		return nil
	}
	for _, ins := range instructions(string(dockerfile)) {
		f := strings.Fields(ins)
		if len(f) == 0 {
			continue
		}
		switch strings.ToUpper(f[0]) {
		case "FROM":
			nStage++
			if nStage > 64 {
				return nil, nil, fmt.Errorf("%w: more than 64 stages", ErrEgress)
			}
			var args []string
			for _, a := range f[1:] {
				if !strings.HasPrefix(a, "--") {
					args = append(args, a)
				}
			}
			if len(args) == 0 {
				return nil, nil, fmt.Errorf("%w: a FROM with no image", ErrEgress)
			}
			img := args[0]
			if strings.Contains(img, "$") {
				return nil, nil, fmt.Errorf("%w: a FROM that uses a variable cannot be checked: %s", ErrEgress, clip(img))
			}
			if strings.EqualFold(img, "scratch") || stages[strings.ToLower(img)] {
				// no registry
			} else if err := addRef(img, true); err != nil {
				return nil, nil, err
			}
			if len(args) >= 3 && strings.EqualFold(args[1], "as") {
				stages[strings.ToLower(args[2])] = true
			}
		case "COPY":
			for _, a := range f[1:] {
				if v, ok := strings.CutPrefix(a, "--from="); ok {
					if err := addFromRef(v, stages, addRef); err != nil {
						return nil, nil, err
					}
				}
			}
		case "RUN":
			for _, a := range f[1:] {
				if !strings.HasPrefix(a, "--mount=") {
					continue
				}
				for _, kv := range strings.Split(strings.TrimPrefix(a, "--mount="), ",") {
					if v, ok := strings.CutPrefix(kv, "from="); ok {
						if err := addFromRef(v, stages, addRef); err != nil {
							return nil, nil, err
						}
					}
				}
			}
		case "ADD":
			for _, a := range f[1:] {
				if strings.HasPrefix(a, "--") {
					continue
				}
				if h, ok := urlHost(a); ok {
					if !validHost(h) {
						return nil, nil, fmt.Errorf("%w: an ADD url host that cannot be checked: %s", ErrEgress, clip(h))
					}
					set[h] = true
				}
			}
		}
	}
	if nStage == 0 {
		return nil, nil, fmt.Errorf("%w: the Dockerfile has no FROM", ErrEgress)
	}
	for _, x := range extra {
		if strings.Contains(x, "$") {
			return nil, nil, fmt.Errorf("%w: a reference that uses a variable cannot be checked: %s", ErrEgress, clip(x))
		}
		if err := addRef(x, false); err != nil {
			return nil, nil, err
		}
	}
	for h := range set {
		hosts = append(hosts, h)
	}
	for r := range res {
		residuals = append(residuals, r)
	}
	sort.Strings(hosts)
	sort.Strings(residuals)
	return hosts, residuals, nil
}

func addFromRef(v string, stages map[string]bool, addRef func(string, bool) error) error {
	if strings.Contains(v, "$") {
		return fmt.Errorf("%w: a --from that uses a variable cannot be checked: %s", ErrEgress, clip(v))
	}
	if allDigits(v) || stages[strings.ToLower(v)] {
		return nil
	}
	return addRef(v, false)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// instructions joins continuation lines and drops comments and blank lines.
func instructions(df string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(df, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if cur.Len() == 0 && (t == "" || strings.HasPrefix(t, "#")) {
			continue
		}
		if cur.Len() > 0 && strings.HasPrefix(t, "#") {
			continue // a comment line inside a continued instruction
		}
		if strings.HasSuffix(t, "\\") {
			cur.WriteString(strings.TrimSuffix(t, "\\"))
			cur.WriteByte(' ')
			continue
		}
		cur.WriteString(t)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

var reDigestRef = regexp.MustCompile(`^(.+)@sha256:[0-9a-f]{64}$`)

// refHost returns the registry host of an image reference ("docker.io" when it names none) and whether it is pinned by a tag only.
func refHost(ref string) (host string, tagOnly bool, err error) {
	name := ref
	if strings.Contains(ref, "@") {
		m := reDigestRef.FindStringSubmatch(ref)
		if m == nil {
			return "", false, fmt.Errorf("%w: a digest that is not sha256:<64 hex>: %s", ErrEgress, clip(ref))
		}
		name = m[1]
	} else {
		tagOnly = true
	}
	host = "docker.io"
	if i := strings.IndexByte(name, '/'); i > 0 {
		first := name[:i]
		if strings.ContainsAny(first, ".:") || first == "localhost" || strings.ToLower(first) != first && strings.Contains(first, ".") {
			host = first
		}
	}
	if !validHost(host) {
		return "", false, fmt.Errorf("%w: a registry host that cannot be checked: %s", ErrEgress, clip(host))
	}
	return host, tagOnly, nil
}

// urlHost is the host (with its port, lower case as written) of an http or https URL.
func urlHost(a string) (string, bool) {
	for _, p := range []string{"http://", "https://"} {
		if rest, ok := strings.CutPrefix(a, p); ok {
			if i := strings.IndexAny(rest, "/?#"); i >= 0 {
				rest = rest[:i]
			}
			if i := strings.LastIndexByte(rest, '@'); i >= 0 {
				rest = rest[i+1:]
			}
			return rest, true
		}
	}
	return "", false
}
