// Package maps holds map profiles: the stations of an LED METAR map in LED
// order, so a controller can ask for its whole map by name and walk the
// answer and its LED strip together.
//
// Profiles are JSON files. The ones in profiles/ are built in; more can be
// loaded from a directory (MAPS_DIR, e.g. a ConfigMap), and a profile there
// replaces a built-in one with the same id, so LED order can be fixed without
// a release.
package maps

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

//go:embed profiles/*.json
var builtin embed.FS

// DefaultWindKt is the wind or gust, in knots, at which a station is flagged
// windy when a profile doesn't say.
const DefaultWindKt = 25

// MaxLEDs bounds a profile's length.
const MaxLEDs = 1000

// Profile is one map.
type Profile struct {
	// ID names the map in URLs: lowercase letters, digits and dashes.
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Home is the map's home airport, if it has one (often lit differently).
	Home string `json:"home,omitempty"`
	// WindKt is the wind or gust at which a station is flagged windy.
	WindKt int `json:"windKt,omitempty"`
	// Stations lists one identifier per LED, in LED order. An empty string
	// is an LED with no station (a legend, a gap), kept so indexes line up.
	Stations []string `json:"stations"`
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// normalize upper-cases the stations, fills in defaults and checks the rest.
func (p *Profile) normalize() error {
	if !idPattern.MatchString(p.ID) {
		return fmt.Errorf("id %q: use lowercase letters, digits and dashes", p.ID)
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		p.Name = p.ID
	}
	p.Home = strings.ToUpper(strings.TrimSpace(p.Home))
	if p.WindKt == 0 {
		p.WindKt = DefaultWindKt
	}
	if p.WindKt < 0 {
		return fmt.Errorf("%s: windKt %d is negative", p.ID, p.WindKt)
	}
	if len(p.Stations) == 0 || len(p.Stations) > MaxLEDs {
		return fmt.Errorf("%s: has %d stations; 1 to %d allowed", p.ID, len(p.Stations), MaxLEDs)
	}
	for i, s := range p.Stations {
		s = strings.ToUpper(strings.TrimSpace(s))
		if strings.ContainsAny(s, " ,\t\n") {
			return fmt.Errorf("%s: LED %d: %q is not an identifier", p.ID, i, s)
		}
		p.Stations[i] = s
	}
	return nil
}

// Set is the loaded profiles.
type Set struct {
	byID map[string]*Profile
	ids  []string
}

// Load reads the built-in profiles and then, if dir is not empty, every
// *.json in dir; those replace built-in profiles with the same id. It
// returns the ids that dir replaced.
func Load(dir string) (*Set, []string, error) {
	set := &Set{byID: map[string]*Profile{}}
	if _, err := set.add(builtin, "profiles", false); err != nil {
		return nil, nil, fmt.Errorf("built-in profiles: %w", err)
	}
	var replaced []string
	if dir != "" {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return nil, nil, fmt.Errorf("MAPS_DIR %s is not a readable directory", dir)
		}
		var err error
		if replaced, err = set.add(os.DirFS(dir), ".", true); err != nil {
			return nil, nil, fmt.Errorf("MAPS_DIR %s: %w", dir, err)
		}
	}
	for id := range set.byID {
		set.ids = append(set.ids, id)
	}
	sort.Strings(set.ids)
	return set, replaced, nil
}

// add reads dir/*.json from fsys. With override, a profile replaces one
// already loaded with the same id (and its id is returned); without, that is
// an error. Two files in the same directory may never share an id.
func (s *Set) add(fsys fs.FS, dir string, override bool) (replaced []string, err error) {
	names, err := fs.Glob(fsys, path.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	seen := map[string]string{}
	var errs []error
	for _, name := range names {
		base := path.Base(name)
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		p := new(Profile)
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(p); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", base, err))
			continue
		}
		if err := p.normalize(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", base, err))
			continue
		}
		if other, dup := seen[p.ID]; dup {
			errs = append(errs, fmt.Errorf("%s and %s both have id %q", other, base, p.ID))
			continue
		}
		seen[p.ID] = base
		if _, exists := s.byID[p.ID]; exists {
			if !override {
				errs = append(errs, fmt.Errorf("%s: duplicate id %q", base, p.ID))
				continue
			}
			replaced = append(replaced, p.ID)
		}
		s.byID[p.ID] = p
	}
	sort.Strings(replaced)
	return replaced, errors.Join(errs...)
}

// Get returns the profile with this id.
func (s *Set) Get(id string) (*Profile, bool) {
	p, ok := s.byID[strings.ToLower(id)]
	return p, ok
}

// All returns the profiles sorted by id.
func (s *Set) All() []*Profile {
	out := make([]*Profile, 0, len(s.ids))
	for _, id := range s.ids {
		out = append(out, s.byID[id])
	}
	return out
}
