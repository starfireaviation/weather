package maps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltin(t *testing.T) {
	set, replaced, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(replaced) != 0 {
		t.Errorf("replaced = %v", replaced)
	}
	p, ok := set.Get("KLZU-Gift")
	if !ok {
		t.Fatal("klzu-gift missing")
	}
	if len(p.Stations) != 47 || p.Stations[0] != "KLZU" || p.Home != "KLZU" || p.WindKt != 25 {
		t.Errorf("klzu-gift = %d stations, first %s, home %s, wind %d", len(p.Stations), p.Stations[0], p.Home, p.WindKt)
	}
	seen := map[string]bool{}
	for _, s := range p.Stations {
		if seen[s] {
			t.Errorf("%s listed twice", s)
		}
		seen[s] = true
	}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDirReplacesAndAdds(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "klzu.json", `{"id":"klzu-gift","name":"Rewired","stations":["kpdk"," katl ",""]}`)
	write(t, dir, "hangar.json", `{"id":"hangar-1","stations":["KLZU"]}`)
	write(t, dir, "notes.txt", `ignored`)
	set, replaced, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(replaced, ",") != "klzu-gift" {
		t.Errorf("replaced = %v", replaced)
	}
	p, _ := set.Get("klzu-gift")
	if p.Name != "Rewired" || strings.Join(p.Stations, ",") != "KPDK,KATL," || p.WindKt != DefaultWindKt {
		t.Errorf("klzu-gift = %+v", p)
	}
	h, _ := set.Get("hangar-1")
	if h.Name != "hangar-1" {
		t.Errorf("name defaults to id, got %q", h.Name)
	}
	var ids []string
	for _, p := range set.All() {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "hangar-1,klzu-gift" {
		t.Errorf("All = %v", ids)
	}
}

func TestDirErrors(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"bad id":        {"a.json": `{"id":"Bad_ID","stations":["KLZU"]}`},
		"no stations":   {"a.json": `{"id":"a","stations":[]}`},
		"unknown field": {"a.json": `{"id":"a","station":["KLZU"]}`},
		"not json":      {"a.json": `{`},
		"bad station":   {"a.json": `{"id":"a","stations":["KLZU KATL"]}`},
		"negative wind": {"a.json": `{"id":"a","windKt":-1,"stations":["KLZU"]}`},
		"same id twice": {"a.json": `{"id":"a","stations":["KLZU"]}`, "b.json": `{"id":"a","stations":["KATL"]}`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, body := range files {
				write(t, dir, f, body)
			}
			if _, _, err := Load(dir); err == nil {
				t.Error("no error")
			}
		})
	}
	if _, _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing MAPS_DIR should be an error")
	}
}
