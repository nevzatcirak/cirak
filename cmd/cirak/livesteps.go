package main

import (
	"os"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// bridgeSteps (LIVE-1, #3001) is where the runs the Bridge starts in a workspace note their steps, and where the console's live view reads them: one for the process, as bridgeLogins is.
var bridgeSteps = steps.NewBoard()

// liveMachineName is the name of the machine this Bridge runs on as the live view gives it out: the host's name, in the plain form of a file name (no path, control or format character, 80 characters
// at most), "" when it cannot be read.
func liveMachineName() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return steps.SafeName(h)
}
