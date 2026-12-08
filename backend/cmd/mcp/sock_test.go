package main

import "runtime"

// missingSock is a Docker endpoint that does not exist on this OS.
func missingSock(name string) string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/dockpilot-" + name
	}
	return "unix:///tmp/dockpilot-" + name + ".sock"
}

// localSock is the default Docker endpoint on this OS.
func localSock() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}
	return "unix:///var/run/docker.sock"
}
