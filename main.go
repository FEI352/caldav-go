package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	argv0 := filepath.Base(os.Args[0])
	args := os.Args[1:]
	var code int
	switch argv0 {
	case "caldav-push":
		code = runPush(args)
	case "caldav-mod":
		code = runMod(args)
	case "caldav-schedule":
		code = runSchedule(args)
	default:
		// explicit form: caldav-go push|mod|schedule ...
		if len(args) == 0 {
			code = runPush(args)
			break
		}
		switch args[0] {
		case "push":
			code = runPush(args[1:])
		case "mod":
			code = runMod(args[1:])
		case "schedule":
			code = runSchedule(args[1:])
		default:
			if strings.HasPrefix(args[0], "-") {
				code = runPush(args)
			} else {
				// treat as push positional form
				code = runPush(args)
			}
		}
	}
	os.Exit(code)
}
