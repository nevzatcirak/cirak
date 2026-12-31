package steps

import "regexp"

var (
	modelNew   = regexp.MustCompile(`^claude-([a-z]+)-(\d{1,2})(?:-(\d{1,2}))?(?:-\d{8})?(?:\[1m\])?$`)
	modelOld   = regexp.MustCompile(`^claude-(\d{1,2})(?:-(\d{1,2}))?-([a-z]+)(?:-\d{8})?(?:\[1m\])?$`)
	modelPlain = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
)

// ShortModel is a model's id in short readable form ("claude-sonnet-4-5-20250929" is "Sonnet 4.5"). An id of another shape is given as it is when it is plain (letters, digits, . _ -; 40 at most),
// else "": it is never guessed, and never replaced by the model that was configured.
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
	if modelPlain.MatchString(id) {
		return id
	}
	return ""
}
