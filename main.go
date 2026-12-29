package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/FEI352/caldav-go/caldav"
)

func main() {
	argv0 := filepath.Base(os.Args[0])
	args := os.Args[1:]
	var code int
	switch argv0 {
	case "caldav-push":
		code = caldav.RunPush(args)
	case "caldav-mod":
		code = caldav.RunMod(args)
	case "caldav-schedule":
		code = caldav.RunSchedule(args)
	default:
		// explicit form: caldav-go push|mod|schedule ...
		if len(args) == 0 {
			code = caldav.RunPush(args)
			break
		}
		switch args[0] {
		case "push":
			code = caldav.RunPush(args[1:])
		case "mod":
			code = caldav.RunMod(args[1:])
		case "schedule":
			code = caldav.RunSchedule(args[1:])
		default:
			if strings.HasPrefix(args[0], "-") {
				code = caldav.RunPush(args)
			} else {
				// treat as push positional form
				code = caldav.RunPush(args)
			}
		}
	}
	os.Exit(code)
}
