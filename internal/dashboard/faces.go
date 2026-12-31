package dashboard

import (
	"sort"
	"strings"
	"unicode"
)

// CONSOLE-S3: the face of an agent. The faces of the crafts are files of the console's own (assets/faces, named by the craft: the desk's eleven, then the other seven drawn in their way); a name without one (a
// name the desk never drew) shows its plain first letter instead, never a broken picture. A numbered name (`hopper-2`) has the face of its craft.

// faceFiles are the names of the embedded face files, sorted.
func faceFiles() []string {
	ents, err := assets.ReadDir("assets/faces")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".svg") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

var faceSet = func() map[string]bool {
	m := map[string]bool{}
	for _, f := range faceFiles() {
		m[strings.TrimSuffix(f, ".svg")] = true
	}
	return m
}()

// agentFace returns the face's address, or "" and the plain first letter (upper case) for a name that has none.
func agentFace(name string) (src, letter string) {
	base := name
	if i := strings.LastIndexByte(name, '-'); i > 0 && strings.Trim(name[i+1:], "0123456789") == "" && name[i+1:] != "" {
		base = name[:i]
	}
	if faceSet[base] {
		return "/faces/" + base + ".svg", ""
	}
	for _, r := range name {
		return "", string(unicode.ToUpper(r))
	}
	return "", "?"
}
