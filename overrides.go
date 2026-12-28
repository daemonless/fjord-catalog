package main

import (
	"embed"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// overrides/<source>/<app>.yaml: what a provider cannot read from an app's
// own metadata (linuxserver's readme-vars, a daemonless compose), one file per app, each naming where the fact comes from
// (source, and why: the line it rests on). Reviewed like code, read like data.
//
//go:embed overrides/linuxserver/*.yaml overrides/daemonless/*.yaml
var overrideFiles embed.FS

// lsOverride is one app's corrections.
type lsOverride struct {
	Source string `yaml:"source"`
	Why    string `yaml:"why"`
	// WebPort: the Open link's port where readme-vars list none (plex, on
	// host networking), or where a daemonless image's cit cannot test its web
	// UI (transmission-wireguard needs a VPN to start).
	WebPort string `yaml:"web_port"`
	// NoWeb: answers HTTP, but nothing a person opens (an API another app
	// calls): no Open link, whatever cit tests.
	NoWeb bool `yaml:"no_web"`
	// Login: its own login variables, made up at install (password_var), or
	// the default it ships with (user, password), or only a note.
	Login *struct {
		UserVar     string   `yaml:"user_var"`
		UserDefault string   `yaml:"user_default"`
		PasswordVar string   `yaml:"password_var"`
		User        string   `yaml:"user"`
		Password    string   `yaml:"password"`
		Note        string   `yaml:"note"`
		Env         []string `yaml:"env"`
	} `yaml:"login"`
	// GivenSecrets are secrets only their owner has, from an outside service
	// (duckdns's TOKEN): asked for at install, never made up.
	GivenSecrets []string `yaml:"given_secrets"`
}

var (
	lsOverrides = mustLoadOverrides("overrides/linuxserver")
	dlOverrides = mustLoadOverrides("overrides/daemonless")
)

func mustLoadOverrides(dir string) map[string]lsOverride {
	out, err := loadOverrides(dir)
	if err != nil {
		panic(err) // a broken override file is a build error; the tests read them all
	}
	return out
}

func loadOverrides(dir string) (map[string]lsOverride, error) {
	entries, err := overrideFiles.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]lsOverride{}
	for _, e := range entries {
		raw, err := overrideFiles.ReadFile(path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var o lsOverride
		dec := yaml.NewDecoder(strings.NewReader(string(raw)))
		dec.KnownFields(true) // a misspelt key would be ignored silently
		if err := dec.Decode(&o); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if o.Source == "" || o.Why == "" {
			return nil, fmt.Errorf("%s: no source or why: every override says where it comes from", e.Name())
		}
		out[strings.TrimSuffix(e.Name(), ".yaml")] = o
	}
	return out, nil
}

// applyWeb gives a daemonless app the Open link its override names: none
// (no_web), or the port its cit could not mark as a web UI.
func applyWeb(xf *xFjord, o lsOverride) {
	switch {
	case o.NoWeb:
		xf.Info.WebPort, xf.Info.WebHTTPS = "", false
	case o.WebPort != "" && xf.Info.WebPort == "":
		xf.Info.WebPort = o.WebPort
	}
}

// lsioLogin is the override's login, false when it has none.
func (o lsOverride) lsioLogin() (lsioLogin, bool) {
	if o.Login == nil {
		return lsioLogin{}, false
	}
	l := o.Login
	return lsioLogin{userVar: l.UserVar, userDefault: l.UserDefault, passVar: l.PasswordVar,
		user: l.User, password: l.Password, note: l.Note, env: l.Env}, true
}

// applyLogin gives a daemonless app the login its override names: the
// card's user and password, and its password setting made a required
// secret so fjord makes it up -- paperless's admin is optional in its
// compose, and left empty there is no admin to sign in as. A setting the
// compose does not have leaves the app without a login, and says so.
func applyLogin(xf *xFjord, o lsOverride) error {
	lg, ok := o.lsioLogin()
	if !ok {
		return nil
	}
	find := func(name string) *variable {
		for i := range xf.Variables {
			if xf.Variables[i].Name == name {
				return &xf.Variables[i]
			}
		}
		return nil
	}
	l := &login{User: lg.user, Password: lg.password, Note: lg.note}
	if lg.userVar != "" {
		v := find(lg.userVar)
		if v == nil {
			return fmt.Errorf("login: the compose has no %s", lg.userVar)
		}
		v.Optional = false
		if v.Default == "" {
			v.Default = lg.userDefault
		}
		l.User = "${" + lg.userVar + "}"
	}
	if lg.passVar != "" {
		v := find(lg.passVar)
		if v == nil {
			return fmt.Errorf("login: the compose has no %s", lg.passVar)
		}
		v.Type, v.Optional, v.Default, v.Generate = "secret", false, "", nil
		l.Password = "${" + lg.passVar + "}"
	}
	xf.Login = l
	return nil
}

// composeLogin is x-daemonless.login in compose.yaml, 1:1 with x-fjord.login.
// User accepts "${VAR}", "${VAR:-default}", or a literal username; Password
// accepts "${VAR}" (promoted to a required generated secret unless choice-owned)
// or a literal default password.
type composeLogin struct {
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Note     string `yaml:"note"`
}

var (
	composeVarRefRe   = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)
	composeLoginVarRe = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}$`)
)

// parseComposeWeb parses x-daemonless.web_port (int/string container port,
// "${VAR}" in stacks, or boolean false for no web UI) and x-daemonless.web_https.
func parseComposeWeb(rawPort any, rawHTTPS *bool) (port string, disabled bool, https *bool, err error) {
	https = rawHTTPS
	if rawPort == nil {
		return "", false, https, nil
	}
	switch v := rawPort.(type) {
	case bool:
		if !v {
			return "", true, https, nil
		}
		return "", false, nil, fmt.Errorf("x-daemonless.web_port: must be a port number, \"${VAR}\", or false (got true)")
	case int:
		if v < 1 || v > 65535 {
			return "", false, nil, fmt.Errorf("x-daemonless.web_port: port %d out of range 1-65535", v)
		}
		return strconv.Itoa(v), false, https, nil
	case int64:
		if v < 1 || v > 65535 {
			return "", false, nil, fmt.Errorf("x-daemonless.web_port: port %d out of range 1-65535", v)
		}
		return strconv.FormatInt(v, 10), false, https, nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return "", false, https, nil
		}
		if strings.EqualFold(s, "false") {
			return "", true, https, nil
		}
		if composeVarRefRe.MatchString(s) {
			return s, false, https, nil
		}
		n, perr := strconv.Atoi(s)
		if perr != nil || n < 1 || n > 65535 {
			return "", false, nil, fmt.Errorf("x-daemonless.web_port: invalid port %q", v)
		}
		return strconv.Itoa(n), false, https, nil
	default:
		return "", false, nil, fmt.Errorf("x-daemonless.web_port: unsupported type %T", rawPort)
	}
}

// applyComposeWeb applies explicit x-daemonless.web_port / web_https over
// CIT-derived defaults. Unlike legacy applyWeb, an explicit compose web_port
// unconditionally overrides CIT.
func applyComposeWeb(xf *xFjord, port string, disabled bool, https *bool) {
	if disabled {
		xf.Info.WebPort, xf.Info.WebHTTPS = "", false
		return
	}
	if port != "" {
		if !strings.HasPrefix(port, "${") && hasVar(xf.Variables, "WEB_PORT") {
			xf.Info.WebPort = "${WEB_PORT}"
		} else {
			xf.Info.WebPort = port
		}
	}
	if https != nil {
		xf.Info.WebHTTPS = *https
	}
}

// choiceOwnedVars returns variable names owned by x-fjord.choices options
// (ask or secrets). Those variables remain optional at top-level xf.Variables
// so choosing a different option does not block install.
func choiceOwnedVars(choices []choice) map[string]bool {
	owned := map[string]bool{}
	for _, c := range choices {
		for _, opt := range c.Options {
			for _, a := range opt.Ask {
				if a.Name != "" {
					owned[a.Name] = true
				}
			}
			for _, s := range opt.Secrets {
				if s != "" {
					owned[s] = true
				}
			}
		}
	}
	return owned
}

// applyComposeLogin applies x-daemonless.login directly onto xf.Variables and
// xf.Login. Variables referenced by ${VAR} or ${VAR:-default} must exist in
// xf.Variables (or xf.Choices); non-choice variables become required, and a
// referenced password variable becomes a generated secret with no example default.
func applyComposeLogin(xf *xFjord, cl *composeLogin) error {
	if cl == nil {
		return nil
	}
	find := func(name string) *variable {
		for i := range xf.Variables {
			if xf.Variables[i].Name == name {
				return &xf.Variables[i]
			}
		}
		return nil
	}
	choiceVars := choiceOwnedVars(xf.Choices)
	l := &login{Note: strings.TrimSpace(cl.Note)}

	if u := strings.TrimSpace(cl.User); u != "" {
		if m := composeLoginVarRe.FindStringSubmatch(u); m != nil {
			name, def := m[1], m[2]
			v := find(name)
			if v == nil && !choiceVars[name] {
				return fmt.Errorf("x-daemonless.login.user: the compose has no %s", name)
			}
			if v != nil {
				if !choiceVars[name] {
					v.Optional = false
				}
				if v.Default == "" && def != "" {
					v.Default = def
				}
			}
			l.User = "${" + name + "}"
		} else {
			l.User = u
		}
	}

	if p := strings.TrimSpace(cl.Password); p != "" {
		if m := composeLoginVarRe.FindStringSubmatch(p); m != nil {
			name := m[1]
			v := find(name)
			if v == nil && !choiceVars[name] {
				return fmt.Errorf("x-daemonless.login.password: the compose has no %s", name)
			}
			if v != nil {
				v.Type = "secret"
				v.Default = ""
				v.Generate = nil
				if !choiceVars[name] {
					v.Optional = false
				}
			}
			l.Password = "${" + name + "}"
		} else {
			l.Password = p
		}
	}

	if l.User == "" && l.Password == "" && l.Note == "" {
		return nil
	}
	xf.Login = l
	return nil
}
