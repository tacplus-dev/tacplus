// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A service says how it runs in its fleet's box, the fleetbox image that runs
// every service of a fleet in one container (#951; decided 2026-11-28: the
// service's own run facts, read at the commit the fleet locks, like
// contribute). The fleet build writes it into the box's manifest and box lock
// (tacplus-dev/fleetbox docs/USER.md, The manifest and The box lock, version
// 1); depends_on comes from the fleet's closure, never from here:
//
//	kind: service
//	box:
//	  copy: [{from: /usr/local/bin/oauth, to: /opt/oauth/oauth}]   # from its release image into the box
//	  binary: /opt/oauth/oauth          # or /usr/bin/java, the jar among its copies
//	  args: ["--config", "{config}"]
//	  ports: [9001]
//	  readiness: {http: {port: 9001, path: /healthz}}
//	  config: {secrets: oauth}
type Box struct {
	Copy               []BoxCopy         `yaml:"copy"`
	Binary             string            `yaml:"binary"`
	Args               []string          `yaml:"args,omitempty"`
	Env                map[string]string `yaml:"env,omitempty"`
	Ports              []int             `yaml:"ports,omitempty"`
	Readiness          *BoxReadiness     `yaml:"readiness,omitempty"`
	Config             *BoxConfig        `yaml:"config,omitempty"`
	StopTimeoutSeconds int               `yaml:"stop_timeout_seconds,omitempty"`
}

// BoxCopy is a file or directory of the service's release image (From) and
// where the box puts it (To).
type BoxCopy struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// BoxReadiness is how the box's supervisor knows the service is ready:
// exactly one check. Zero timeouts are fleetbox's defaults.
type BoxReadiness struct {
	TCP            *BoxTCPCheck  `yaml:"tcp,omitempty"`
	HTTP           *BoxHTTPCheck `yaml:"http,omitempty"`
	Exec           *BoxExecCheck `yaml:"exec,omitempty"`
	TimeoutSeconds int           `yaml:"timeout_seconds,omitempty"`
	IntervalMS     int           `yaml:"interval_ms,omitempty"`
}

// BoxTCPCheck is ready when 127.0.0.1:Port accepts a connection.
type BoxTCPCheck struct {
	Port int `yaml:"port"`
}

// BoxHTTPCheck is ready when GET Path on 127.0.0.1:Port answers 2xx.
type BoxHTTPCheck struct {
	Port int    `yaml:"port"`
	Path string `yaml:"path,omitempty"`
}

// BoxExecCheck is ready when Command exits 0.
type BoxExecCheck struct {
	Command []string `yaml:"command"`
}

// BoxConfig is what of the deployment's uni-config the box renders for the
// service: its entry in services (Service, by default its name) and in
// secrets (Secrets, when it has any).
type BoxConfig struct {
	Service string `yaml:"service,omitempty"`
	Secrets string `yaml:"secrets,omitempty"`
}

// BoxJava is the fleetbox image's Java runtime, the binary of a Java service.
const BoxJava = "/usr/bin/java"

// BoxReserved are the fleetbox image's own paths, which no copy may land on,
// over or under.
var BoxReserved = []string{"/usr/local/bin/fleetbox", "/etc/fleetbox", "/run/fleetbox", BoxJava}

var (
	// boxPathComponentRe is a component of a path a Dockerfile's COPY reads
	// as it is (fleetbox's rule).
	boxPathComponentRe = regexp.MustCompile(`^[A-Za-z0-9._+@=,:-]+$`)
	envNameRe          = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// BoxPath reports whether p is an absolute path of letters, digits and
// ._+@=,:- alone, with no . or .. component: what the box lock accepts.
func BoxPath(p string) bool {
	if p == "/" {
		return true
	}
	rest, ok := strings.CutPrefix(p, "/")
	if !ok {
		return false
	}
	for _, c := range strings.Split(rest, "/") {
		if c == "." || c == ".." || !boxPathComponentRe.MatchString(c) {
			return false
		}
	}
	return true
}

// BoxWithin reports whether inner is outer or under it.
func BoxWithin(outer, inner string) bool {
	return outer == "/" || inner == outer || strings.HasPrefix(inner, outer+"/")
}

// CheckBox refuses a box section that is not a service's, or that the box's
// manifest or lock would refuse for this service alone. nil is fine for any
// kind.
func CheckBox(kind string, b *Box) error {
	if b == nil {
		return nil
	}
	if kind != KindService {
		stated := "states no kind"
		if kind != "" {
			stated = fmt.Sprintf("is kind: %s", kind)
		}
		return fmt.Errorf("%s: box: only a kind: service project runs in its fleet's box; this one %s", Filename, stated)
	}
	if len(b.Copy) == 0 {
		return fmt.Errorf("%s: box: copy: names nothing; the box takes at least the service's binary or jar from its release image", Filename)
	}
	type target struct{ path, owner string }
	var targets []target
	for _, r := range BoxReserved {
		targets = append(targets, target{r, "the fleetbox image's own " + r})
	}
	for _, c := range b.Copy {
		for _, p := range []string{c.From, c.To} {
			if !BoxPath(p) {
				return fmt.Errorf("%s: box: copy: %q is not an absolute path of letters, digits and ._+@=,:- alone", Filename, p)
			}
		}
		for _, t := range targets {
			if BoxWithin(t.path, c.To) || BoxWithin(c.To, t.path) {
				return fmt.Errorf("%s: box: copy: %s lands over %s", Filename, c.To, t.owner)
			}
		}
		targets = append(targets, target{c.To, c.To})
	}
	if b.Binary == "" {
		return fmt.Errorf("%s: box: binary is required: the absolute path the box runs, %s for a Java service", Filename, BoxJava)
	}
	if b.Binary != BoxJava {
		copied := false
		for _, c := range b.Copy {
			copied = copied || BoxWithin(c.To, b.Binary)
		}
		if !copied {
			return fmt.Errorf("%s: box: binary %s is neither the Java runtime (%s) nor under one of its copies", Filename, b.Binary, BoxJava)
		}
	}
	seen := map[int]bool{}
	for _, p := range b.Ports {
		if p < 1 || p > 65535 {
			return fmt.Errorf("%s: box: port %d is not a port", Filename, p)
		}
		if seen[p] {
			return fmt.Errorf("%s: box: lists port %d twice", Filename, p)
		}
		seen[p] = true
	}
	if r := b.Readiness; r != nil {
		n := 0
		for _, set := range []bool{r.TCP != nil, r.HTTP != nil, r.Exec != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("%s: box: readiness has %d checks; it has exactly one of tcp, http, exec", Filename, n)
		}
		switch {
		case r.TCP != nil && (r.TCP.Port < 1 || r.TCP.Port > 65535):
			return fmt.Errorf("%s: box: readiness tcp port %d is not a port", Filename, r.TCP.Port)
		case r.HTTP != nil && (r.HTTP.Port < 1 || r.HTTP.Port > 65535):
			return fmt.Errorf("%s: box: readiness http port %d is not a port", Filename, r.HTTP.Port)
		case r.Exec != nil && len(r.Exec.Command) == 0:
			return fmt.Errorf("%s: box: readiness exec has no command", Filename)
		case r.TimeoutSeconds < 0 || r.IntervalMS < 0:
			return fmt.Errorf("%s: box: readiness timeout_seconds and interval_ms are not negative", Filename)
		}
	}
	names := make([]string, 0, len(b.Env))
	for k := range b.Env {
		names = append(names, k)
	}
	sort.Strings(names)
	uses := func(placeholder string) bool {
		for _, a := range b.Args {
			if strings.Contains(a, placeholder) {
				return true
			}
		}
		for _, v := range b.Env {
			if strings.Contains(v, placeholder) {
				return true
			}
		}
		return false
	}
	for _, k := range names {
		if !envNameRe.MatchString(k) {
			return fmt.Errorf("%s: box: env %q is not a variable name", Filename, k)
		}
	}
	if uses("{config}") && b.Config == nil {
		return fmt.Errorf("%s: box: uses {config} and has no config; add config: {} to render the service's entry of the uni-config", Filename)
	}
	if uses("{secrets}") && (b.Config == nil || b.Config.Secrets == "") {
		return fmt.Errorf("%s: box: uses {secrets} and has no config.secrets", Filename)
	}
	if b.StopTimeoutSeconds < 0 {
		return fmt.Errorf("%s: box: stop_timeout_seconds %d is negative", Filename, b.StopTimeoutSeconds)
	}
	return nil
}
