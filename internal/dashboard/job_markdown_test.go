package dashboard

import "testing"

// LIVE-EYES-31 item 6 (#3040): "Its job, from Chat" is plain text: the Markdown marks a title carries (`**`, backticks, headings, links, bullets) are not shown; the words and names stay.
func TestAJobTitleIsPlainTextWithoutMarkdownMarks(t *testing.T) {
	for in, want := range map[string]string{
		"**Fix** the `login` page":              "Fix the login page",
		"## Make the first page faster":         "Make the first page faster",
		"> quoted job":                          "quoted job",
		"- write the tests":                     "write the tests",
		"* write the tests":                     "write the tests",
		"1. write the tests":                    "write the tests",
		"See [the docs](https://example.com/x)": "See the docs",
		"~~old~~ new job":                       "old new job",
		"__Bold__ and *italic* and _under_":     "Bold and italic and under",
		"```go run```":                          "go run",
		"Fix my_file_name and a*b*c":            "Fix my_file_name and a*b*c",
		"Plain job":                             "Plain job",
		"Cost is 5*3 and 2 * 4":                 "Cost is 5*3 and 2 * 4",
		"**":                                    "",
		"  `` ":                                 "",
	} {
		if got := cleanJobTitle(in); got != want {
			t.Errorf("cleanJobTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
