//go:build !unix

package main

// noFollowNonBlock has no flags here; the Bridge's workspaces are a Unix feature and the regular-file check still refuses a FIFO or a device.
const noFollowNonBlock = 0
