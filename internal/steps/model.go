package steps

import "regexp"

var (
	modelNew = regexp.MustCompile(`^claude-([a-z]+)-(\d{1,2})(?:-(\d{1,2}))?(?:-\d{8})?(?:\[1m\])?$`)
	modelOld = regexp.MustCompile(`^claude-(\d{1,2})(?:-(\d{1,2}))?-([a-z]+)(?:-\d{8})?(?:\[1m\])?$`)
)

// ShortModel is a model's id in short readable form ("claude-sonnet-4-5-20250929" is "Sonnet 4.5"). Only the two known shapes of Claude's ids are read; any other id is "" (FIX-3035 P3-3: a project can
// name its own alias, and its text is not shown on the map). It is never guessed, and never replaced by the model that was configured.
func ShortModel(id string) string {
	title := func(s string) string { return string(s[0]-32) + s[1:] }
	if m := modelNew.FindStringSubmatch(id); m != nil {
		v := m[2]
		if m[3] != "" {
			v += "." + m[3]
		}
		return title(m[1]) + " " + v
	}
	if m := modelOld.FindStringSubmatch(id); m != nil {
		v := m[1]
		if m[2] != "" {
			v += "." + m[2]
		}
		return title(m[3]) + " " + v
	}
	return ""
}
