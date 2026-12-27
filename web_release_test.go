package main

import (
	"regexp"
	"strings"
	"testing"
)

// A previous home-screen worker may control the first load after deployment.
// Every executable and stylesheet must escape that worker's old cache.
func TestInstalledShellRevision(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := assets.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	index, worker := read("index.html"), read("sw.js")
	revision := regexp.MustCompile(`(?m)^const revision = '([0-9.-]+)'`).FindStringSubmatch(worker)
	if len(revision) != 2 {
		t.Fatal("missing worker revision")
	}
	files, err := assets.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		name := f.Name()
		if name == "sw.js" || !(strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css")) {
			continue
		}
		if !strings.Contains(worker, "'/"+name+"'") || strings.Count(index, `"`+name+"?v="+revision[1]+`"`) != 1 || strings.Contains(index, `"`+name+`"`) {
			t.Errorf("%s must be included once with revision %s and precached", name, revision[1])
		}
	}
}
