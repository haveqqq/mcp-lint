package main

import (
	"embed"
	"io/fs"
)

// demoFixtures is the bundled demo tree. testdata/demo/home lays out a fake
// HOME (plus the Windows APPDATA subtree), so --demo exercises exactly the same
// discovery/extraction code as a real machine without touching real configs.
//
//go:embed all:testdata/demo/home
var demoFixtures embed.FS

// demoEnv returns the --demo environment. Every read resolves inside the
// embedded tree; Home is a virtual label, not a user path.
func demoEnv() Env {
	sub, err := fs.Sub(demoFixtures, "testdata")
	if err != nil {
		panic(err) // compile-time constant prefix: unreachable
	}
	return Env{
		Home:    "demo/home",
		AppData: "demo/home/AppData/Roaming",
		Cwd:     "demo/home/project",
		Demo:    true,
		FS:      sub,
	}
}
