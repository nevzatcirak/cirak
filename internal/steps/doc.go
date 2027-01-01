// Package steps turns the records of a Claude Code run into STEPS for the console's live view (LIVE-1, #3001, D245): one step is a kind (think, read, write, command, test, net, git, helper, message), a
// time, at most a file's BASE name, whether it failed and which thread made it. It is pure: it holds no path, no command text, no address, no prompt and no tool output, and nothing here can give
// one out, because none is ever kept (the tests plant a secret in each of those places). The Board keeps the last steps of each agent in memory; FromRecs reads them back from the end of the Bridge's own
// record after a restart. A command is classified by the first words of each of its parts; Test and Git win over the other parts, so the counters say what the agent says it does, they are not an audit.
//
// OPENCODE-LIVE (#3089, D249, D250): the steps of a run OpenCode does for the Bridge are read from the tool parts of the turn's history (opencode.go), under a key of their own (OpenCodeKey); a shell is "command" and an unknown tool is "works".
package steps
