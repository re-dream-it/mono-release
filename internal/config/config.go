// Package config loads and validates mono-release.yaml.
package config

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/Masterminds/semver/v3"
	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"

	"github.com/re-dream-it/mono-release/internal/graph"
)

type Config struct {
	// InitialVersion is used for a component's first release.
	InitialVersion string `yaml:"initial_version"`
	// Releases says for which tags a GitHub/GitLab Release is created: umbrella, components, all or none.
	// Empty means umbrella when the config has umbrellas, otherwise none.
	Releases string `yaml:"releases"`
	// RepositoryURL is the web URL used for commit links in release notes; derived from the remote when empty.
	RepositoryURL string `yaml:"repository_url"`
	// Notes lists which release notes are generated and where they are written.
	Notes []NotesEntry `yaml:"notes"`
	// Branches maps release branches to channels. Empty means every branch releases stable versions.
	Branches   []Branch             `yaml:"branches"`
	Libraries  map[string]Component `yaml:"libraries"`
	Components map[string]Component `yaml:"components"`
	Umbrellas  map[string]Umbrella  `yaml:"umbrellas"`
}

// NotesEntry configures generated release notes: for which component or umbrella, and into which file.
type NotesEntry struct {
	// For is a component or umbrella name, or "*" for all of them.
	For string `yaml:"for"`
	// File is the output path relative to the repository. {name} and {version} are replaced.
	File string `yaml:"file"`
	// History is "latest" (default: only the newest release) or "all" (a changelog of every release).
	History string `yaml:"history"`
}

// Branch describes a release branch. Name may be a glob ("release/*").
// Prerelease is the channel id (e.g. "beta"); empty means stable releases.
type Branch struct {
	Name       string `yaml:"name"`
	Prerelease string `yaml:"prerelease"`
}

var channelRe = regexp.MustCompile(`^[0-9A-Za-z-]+$`)

// ChannelFor returns the prerelease channel for a branch ("" = stable).
// With no branches configured every branch is stable; otherwise an unlisted branch is an error.
func (c *Config) ChannelFor(branch string) (string, error) {
	if len(c.Branches) == 0 {
		return "", nil
	}
	for _, b := range c.Branches {
		if ok, _ := doublestar.Match(b.Name, branch); ok {
			return b.Prerelease, nil
		}
	}
	return "", fmt.Errorf("branch %q is not configured for releases (see branches in config)", branch)
}

// StableBranches returns the explicitly named (non-glob) stable branches.
func (c *Config) StableBranches() []string {
	var names []string
	for _, b := range c.Branches {
		if b.Prerelease == "" && !strings.ContainsAny(b.Name, "*?[{") {
			names = append(names, b.Name)
		}
	}
	return names
}

// Umbrella is a versioned set of components. Its version is bumped by the highest
// bump among the released members; the member versions are stored in the tag message.
type Umbrella struct {
	Members []string `yaml:"members"`
	// All makes the umbrella cover every component (mutually exclusive with Members).
	All bool `yaml:"all"`
}

// MemberNames returns the umbrella's components in stable order.
func (c *Config) MemberNames(u Umbrella) []string {
	if u.All {
		return c.Names()
	}
	return u.Members
}

type Component struct {
	Paths     []string `yaml:"paths"`
	Exclude   []string `yaml:"exclude"`
	DependsOn []string `yaml:"depends_on"`
	// Cascade is the bump applied when a dependency is released: patch (default), minor or none.
	Cascade string `yaml:"cascade"`
	// Scopes are extra Conventional Commit scopes that point at this component, besides its own name:
	// "feat(api): ..." counts for the component when "api" is listed here, even outside its paths.
	Scopes []string `yaml:"scopes"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func Parse(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if c.InitialVersion == "" {
		c.InitialVersion = "1.0.0"
	}
	if err := c.normalizePatterns(); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Names returns component names in stable order.
func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Components))
	for n := range c.Components {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Names become the first part of a Git tag and a field in a manifest.
func validName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "-") &&
		!strings.Contains(name, "..") && !strings.ContainsAny(name, "@ /~^:?*[\\") &&
		!strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 || unicode.IsSpace(r) })
}

func (c *Config) validate() error {
	v, err := semver.StrictNewVersion(c.InitialVersion)
	if err != nil || v.Prerelease() != "" || v.Metadata() != "" {
		return fmt.Errorf("initial_version must be MAJOR.MINOR.PATCH, got %q", c.InitialVersion)
	}
	if len(c.Components) == 0 {
		return fmt.Errorf("config: no components defined")
	}
	switch c.Releases {
	case "", "umbrella", "components", "all", "none":
	default:
		return fmt.Errorf("releases must be umbrella, components, all or none, got %q", c.Releases)
	}
	for _, name := range c.nodeNames() {
		comp, lib := c.Libraries[name]
		kind := "component"
		if lib {
			kind = "library"
			if _, ok := c.Components[name]; ok {
				return fmt.Errorf("library %q clashes with a component", name)
			}
			if comp.Cascade != "" {
				return fmt.Errorf("library %q: cascade belongs on the consuming component", name)
			}
		} else {
			comp = c.Components[name]
		}
		if !validName(name) {
			return fmt.Errorf("%s %q: invalid name for a release tag", kind, name)
		}
		if len(comp.Paths) == 0 {
			return fmt.Errorf("%s %q: paths must not be empty", kind, name)
		}
		switch comp.Cascade {
		case "", "patch", "minor", "none":
		default:
			return fmt.Errorf("%s %q: cascade must be patch, minor or none", kind, name)
		}
		deps := map[string]bool{}
		for _, d := range comp.DependsOn {
			if deps[d] {
				return fmt.Errorf("%s %q: duplicate dependency %q", kind, name, d)
			}
			deps[d] = true
			_, isLibrary := c.Libraries[d]
			if _, ok := c.Components[d]; lib && ok {
				return fmt.Errorf("library %q: dependency %q must be a library", name, d)
			} else if !ok && !isLibrary {
				return fmt.Errorf("%s %q: unknown dependency %q", kind, name, d)
			}
			if d == name {
				return fmt.Errorf("%s %q: depends on itself", kind, name)
			}
		}
	}
	branches := map[string]bool{}
	for i, b := range c.Branches {
		if branches[b.Name] {
			return fmt.Errorf("branches[%d]: duplicate branch %q", i, b.Name)
		}
		branches[b.Name] = true
		if !doublestar.ValidatePattern(b.Name) {
			return fmt.Errorf("branches[%d]: invalid pattern %q", i, b.Name)
		}
		if b.Name == "" {
			return fmt.Errorf("branches[%d]: name must not be empty", i)
		}
		if b.Prerelease != "" && !channelRe.MatchString(b.Prerelease) {
			return fmt.Errorf("branch %q: prerelease must contain only letters, digits and '-'", b.Name)
		}
	}
	if _, err := graph.Topo(c.Deps()); err != nil {
		return err
	}
	for name, u := range c.Umbrellas {
		if !validName(name) {
			return fmt.Errorf("umbrella %q: invalid name for a release tag", name)
		}
		if _, clash := c.Libraries[name]; clash {
			return fmt.Errorf("umbrella %q clashes with a library", name)
		}
		if _, clash := c.Components[name]; clash {
			return fmt.Errorf("umbrella %q: name clashes with a component", name)
		}
		if u.All && len(u.Members) > 0 {
			return fmt.Errorf("umbrella %q: use either all: true or members, not both", name)
		}
		if !u.All && len(u.Members) == 0 {
			return fmt.Errorf("umbrella %q: members must not be empty (or set all: true)", name)
		}
		members := map[string]bool{}
		for _, m := range u.Members {
			if members[m] {
				return fmt.Errorf("umbrella %q: duplicate member %q", name, m)
			}
			members[m] = true
			if _, ok := c.Components[m]; !ok {
				return fmt.Errorf("umbrella %q: unknown member %q", name, m)
			}
		}
	}
	return c.validateNotes()
}

func (c *Config) nodeNames() []string {
	names := c.Names()
	for n := range c.Libraries {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// LibraryDeps follows only unversioned edges. A versioned dependency
// has its own release boundary and propagates through the normal cascade.
func (c *Config) LibraryDeps(component string) []string {
	if len(c.Libraries) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var names []string
	var visit func(string)
	visit = func(n string) {
		lib, ok := c.Libraries[n]
		if !ok || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
		for _, dep := range lib.DependsOn {
			visit(dep)
		}
	}
	for _, dep := range c.Components[component].DependsOn {
		visit(dep)
	}
	sort.Strings(names)
	return names
}

// Deps includes both versioned components and unversioned libraries.
func (c *Config) Deps() map[string][]string {
	m := make(map[string][]string, len(c.Components))
	for n, comp := range c.Components {
		m[n] = comp.DependsOn
	}
	for n, lib := range c.Libraries {
		m[n] = lib.DependsOn
	}
	return m
}

// UmbrellaNames returns umbrella names in stable order.
func (c *Config) UmbrellaNames() []string {
	names := make([]string, 0, len(c.Umbrellas))
	for n := range c.Umbrellas {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Tags are always named "<name>@<version>", for components and umbrellas alike. The format is fixed on
// purpose: everything that looks versions up (the planner, version, manifest, notes) relies on it.

// TagName returns the tag name for a component or umbrella version: "orders@1.4.0".
func (c *Config) TagName(name, version string) string {
	return c.TagPrefix(name) + version
}

// TagPrefix returns the part of the tag name before the version: "orders@".
func (c *Config) TagPrefix(name string) string {
	return name + "@"
}

// ScopeMatches reports whether one of the commit scopes points at the component: its own name or an alias.
func (c *Config) ScopeMatches(component string, scopes []string) bool {
	comp, ok := c.Components[component]
	if !ok {
		comp = c.Libraries[component]
	}
	for _, sc := range scopes {
		if sc == component {
			return true
		}
		for _, alias := range comp.Scopes {
			if sc == alias {
				return true
			}
		}
	}
	return false
}

// ReleaseTargets resolves the "releases" setting: which tags get a GitHub/GitLab Release.
func (c *Config) ReleaseTargets() (umbrellas, components bool) {
	switch c.Releases {
	case "umbrella":
		return true, false
	case "components":
		return false, true
	case "all":
		return true, true
	case "none":
		return false, false
	}
	return len(c.Umbrellas) > 0, false // default: umbrellas only, and only if there are any
}

func (c *Config) validateNotes() error {
	outputs := map[string]int{}
	for i, n := range c.Notes {
		where := fmt.Sprintf("notes[%d]", i)
		if n.For != "*" {
			_, isComp := c.Components[n.For]
			_, isUmb := c.Umbrellas[n.For]
			if !isComp && !isUmb {
				return fmt.Errorf("%s: unknown component or umbrella %q", where, n.For)
			}
		}
		if n.File == "" {
			return fmt.Errorf("%s: file must not be empty", where)
		}
		if n.File == "." || strings.Contains(n.File, "\\") || path.IsAbs(n.File) || n.File != path.Clean(n.File) || strings.HasPrefix(n.File, "..") {
			return fmt.Errorf("%s: file %q must be a clean relative path inside the repository", where, n.File)
		}
		switch n.History {
		case "", "latest", "all":
		default:
			return fmt.Errorf("%s: history must be latest or all, got %q", where, n.History)
		}
		if n.For == "*" && !strings.Contains(n.File, "{name}") {
			return fmt.Errorf("%s: file must contain {name} when for is \"*\"", where)
		}
		targets := []string{n.For}
		if n.For == "*" {
			targets = append(c.Names(), c.UmbrellaNames()...)
		}
		for _, target := range targets {
			file := strings.ReplaceAll(n.File, "{name}", target)
			if prev, ok := outputs[file]; ok {
				return fmt.Errorf("%s: duplicate output %q also used in notes[%d]", where, file, prev)
			}
			outputs[file] = i
		}
		if n.History == "all" && strings.Contains(n.File, "{version}") {
			return fmt.Errorf("%s: file must not contain {version} when history is all", where)
		}
	}
	return nil
}

// normalizePatterns cleans the glob patterns of every component so that common spellings work:
// "./services/orders/**" is the same as "services/orders/**". Patterns are relative to the repository
// root, so an absolute pattern or one that climbs out of it can never match and is rejected.
func (c *Config) normalizePatterns() error {
	for _, name := range c.nodeNames() {
		comp, ok := c.Components[name]
		if !ok {
			comp = c.Libraries[name]
		}
		for _, list := range [][]string{comp.Paths, comp.Exclude} {
			for i, p := range list {
				p = strings.TrimSpace(p)
				for strings.HasPrefix(p, "./") {
					p = strings.TrimPrefix(p, "./")
				}
				if strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") {
					return fmt.Errorf("component or library %q: pattern %q must be relative to the repository root", name, list[i])
				}
				if p == "" || p == "." {
					return fmt.Errorf("component or library %q: empty pattern %q", name, list[i])
				}
				if !doublestar.ValidatePattern(p) {
					return fmt.Errorf("component or library %q: invalid pattern %q", name, p)
				}
				list[i] = p
			}
		}
	}
	return nil
}
