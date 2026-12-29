package main

import "testing"

func TestPathMatch(t *testing.T) {
for _, p := range []string{"/2026-12-30/abc123def", "/20261230/abc123def", "/submit/", "/abc123DEF"} {
t.Logf("%q -> %v", p, archivePath.MatchString(p))
}
}
