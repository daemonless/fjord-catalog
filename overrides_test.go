package main

import (
	"strings"
	"testing"
)

// A daemonless login makes its password a required secret fjord makes up
// (paperless's admin is optional in its compose: empty, no admin), and a
// setting the compose lacks leaves the app without one.
func TestApplyLogin(t *testing.T) {
	xf := xFjord{Variables: []variable{
		{Name: "PAPERLESS_ADMIN_USER", Type: "string", Default: "admin", Optional: true},
		{Name: "PAPERLESS_ADMIN_PASSWORD", Type: "secret", Default: "changeme", Optional: true},
	}}
	if err := applyLogin(&xf, dlOverrides["paperless-ngx"]); err != nil {
		t.Fatal(err)
	}
	u, p := xf.Variables[0], xf.Variables[1]
	if u.Optional || p.Optional || p.Default != "" || p.Type != "secret" {
		t.Errorf("variables %+v %+v", u, p)
	}
	if xf.Login == nil || xf.Login.User != "${PAPERLESS_ADMIN_USER}" || xf.Login.Password != "${PAPERLESS_ADMIN_PASSWORD}" {
		t.Errorf("login %+v", xf.Login)
	}
	none := xFjord{}
	if err := applyLogin(&none, dlOverrides["librenms"]); err == nil || none.Login != nil {
		t.Errorf("no ADMIN_USER in the compose: err %v, login %+v", err, none.Login)
	}
	if err := applyLogin(&none, lsOverride{}); err != nil || none.Login != nil {
		t.Errorf("no override: err %v login %+v", err, none.Login)
	}
}

// An override names a web UI cit could not test, or takes one away; an
// endpoint cit already found is kept.
func TestApplyWeb(t *testing.T) {
	for _, app := range []string{"transmission-wireguard", "adguardhome-sync"} {
		xf := xFjord{}
		applyWeb(&xf, dlOverrides[app])
		if xf.Info.WebPort != "${WEB_PORT}" {
			t.Errorf("%s web_port %q", app, xf.Info.WebPort)
		}
	}
	ml := xFjord{Info: info{WebPort: "3003"}}
	applyWeb(&ml, dlOverrides["immich-ml"])
	if ml.Info.WebPort != "" {
		t.Errorf("immich-ml no_web kept %q", ml.Info.WebPort)
	}
	found := xFjord{Info: info{WebPort: "8080"}}
	applyWeb(&found, lsOverride{WebPort: "9999"})
	if found.Info.WebPort != "8080" {
		t.Errorf("cit's port replaced: %q", found.Info.WebPort)
	}
}

func TestComposeLoginSingleImageAndPrecedence(t *testing.T) {
	compose := `name: couch
x-daemonless:
  title: Couch
  login:
    user: "${COUCHDB_USER:-admin}"
    password: "${COUCHDB_PASSWORD}"
    note: "Sign in at /_utils"
  docs:
    env:
      COUCHDB_USER:
        desc: "Admin user"
        optional: true
      COUCHDB_PASSWORD:
        desc: "Admin password"
        optional: true
        generate: false
services:
  couch:
    image: ghcr.io/daemonless/couch:latest
    environment:
      - COUCHDB_USER=
      - COUCHDB_PASSWORD=changeme
    ports:
      - "5984:5984"
`
	d, err := deriveManifest([]byte(compose), nil, t.TempDir(), "paperless-ngx", nil)
	if err != nil {
		t.Fatalf("deriveManifest: %v", err)
	}
	if d.xf.Login == nil || d.xf.Login.User != "${COUCHDB_USER}" || d.xf.Login.Password != "${COUCHDB_PASSWORD}" || d.xf.Login.Note != "Sign in at /_utils" {
		t.Fatalf("unexpected login (compose must win over paperless-ngx override): %+v", d.xf.Login)
	}
	var uVar, pVar *variable
	for i := range d.xf.Variables {
		switch d.xf.Variables[i].Name {
		case "COUCHDB_USER":
			uVar = &d.xf.Variables[i]
		case "COUCHDB_PASSWORD":
			pVar = &d.xf.Variables[i]
		}
	}
	if uVar == nil || uVar.Optional || uVar.Default != "admin" {
		t.Errorf("COUCHDB_USER = %+v, want required default=admin", uVar)
	}
	if pVar == nil || pVar.Optional || pVar.Type != "secret" || pVar.Default != "" || pVar.Generate != nil {
		t.Errorf("COUCHDB_PASSWORD = %+v, want required generated secret", pVar)
	}
}

func TestComposeLoginLiteralAndChoiceScoped(t *testing.T) {
	// Literal defaults pass through verbatim.
	xfLit := xFjord{}
	if err := applyComposeLogin(&xfLit, &composeLogin{User: "admin", Password: "admin123", Note: "Change on first login."}); err != nil {
		t.Fatal(err)
	}
	if xfLit.Login == nil || xfLit.Login.User != "admin" || xfLit.Login.Password != "admin123" || xfLit.Login.Note != "Change on first login." {
		t.Fatalf("literal login = %+v", xfLit.Login)
	}

	// Choice-owned variables stay optional at top-level xf.Variables (agendav pattern).
	xfChoice := xFjord{
		Variables: []variable{
			{Name: "RADICALE_USER", Type: "string", Optional: true},
			{Name: "RADICALE_PASSWORD", Type: "string", Default: "example", Optional: true},
		},
		Choices: []choice{{
			ID: "caldav",
			Options: []choiceOption{{
				ID: "radicale",
				Ask: []choiceAsk{
					{Name: "RADICALE_USER", Default: "admin"},
					{Name: "RADICALE_PASSWORD", Type: "secret"},
				},
			}},
		}},
	}
	if err := applyComposeLogin(&xfChoice, &composeLogin{User: "${RADICALE_USER:-admin}", Password: "${RADICALE_PASSWORD}"}); err != nil {
		t.Fatal(err)
	}
	if !xfChoice.Variables[0].Optional || xfChoice.Variables[0].Default != "admin" {
		t.Errorf("RADICALE_USER = %+v, want optional=true default=admin", xfChoice.Variables[0])
	}
	if !xfChoice.Variables[1].Optional || xfChoice.Variables[1].Type != "secret" || xfChoice.Variables[1].Default != "" {
		t.Errorf("RADICALE_PASSWORD = %+v, want optional=true secret with empty default", xfChoice.Variables[1])
	}
	if xfChoice.Login == nil || xfChoice.Login.User != "${RADICALE_USER}" || xfChoice.Login.Password != "${RADICALE_PASSWORD}" {
		t.Errorf("choice login = %+v", xfChoice.Login)
	}

	// Unknown referenced variable fails cleanly.
	xfMissing := xFjord{}
	if err := applyComposeLogin(&xfMissing, &composeLogin{User: "${NO_SUCH_VAR}"}); err == nil || !strings.Contains(err.Error(), "NO_SUCH_VAR") {
		t.Errorf("expected error for missing var, got %v", err)
	}
}

func TestComposeWebPortAndHTTPS(t *testing.T) {
	// Non-first container port overrides cit.port and becomes WEB_PORT.
	compose := `name: keycloak
x-daemonless:
  title: Keycloak
  web_port: 8080
  web_https: true
services:
  keycloak:
    image: ghcr.io/daemonless/keycloak:latest
    ports:
      - "9000:9000"
      - "8080:8080"
`
	cfg := `cit:
  mode: health
  port: 9000
`
	d, err := deriveManifest([]byte(compose), []byte(cfg), t.TempDir(), "keycloak", nil)
	if err != nil {
		t.Fatalf("deriveManifest: %v", err)
	}
	if d.xf.Info.WebPort != "${WEB_PORT}" || !d.xf.Info.WebHTTPS {
		t.Fatalf("info web = %q https=%v, want ${WEB_PORT} true", d.xf.Info.WebPort, d.xf.Info.WebHTTPS)
	}
	var webDef, p9000Def string
	for _, v := range d.xf.Variables {
		if v.Name == "WEB_PORT" {
			webDef = v.Default
		}
		if v.Name == "PORT_9000" {
			p9000Def = v.Default
		}
	}
	if webDef != "8080" || p9000Def != "9000" {
		t.Errorf("ports: WEB_PORT=%q PORT_9000=%q, want 8080 and 9000", webDef, p9000Def)
	}

	// web_port: false clears WebPort and WebHTTPS even when CIT detected HTTPS.
	apiCompose := `name: api-only
x-daemonless:
  title: API Only
  web_port: false
services:
  api-only:
    image: ghcr.io/daemonless/api-only:latest
    ports:
      - "3003:3003"
`
	apiCfg := `cit:
  mode: health
  port: 3003
  https: true
`
	da, err := deriveManifest([]byte(apiCompose), []byte(apiCfg), t.TempDir(), "api-only", nil)
	if err != nil {
		t.Fatalf("deriveManifest api-only: %v", err)
	}
	if da.xf.Info.WebPort != "" || da.xf.Info.WebHTTPS {
		t.Fatalf("web_port: false kept web=%q https=%v", da.xf.Info.WebPort, da.xf.Info.WebHTTPS)
	}

	// Stack mode: explicit ${VAR} web_port, web_https, and login.
	stackCompose := `name: app-stack
x-daemonless:
  type: stack
  title: App Stack
  web_port: "${APP_PORT}"
  web_https: true
  login:
    user: "${ADMIN_USER:-root}"
    password: "${ADMIN_PASS}"
services:
  web:
    image: ghcr.io/daemonless/web:latest
    ports:
      - "${APP_PORT:-8443}:8443"
    environment:
      - ADMIN_USER=${ADMIN_USER:-}
      - ADMIN_PASS=${ADMIN_PASS:-}
  db:
    image: ghcr.io/daemonless/postgres:latest
`
	sd, err := deriveManifest([]byte(stackCompose), nil, t.TempDir(), "app-stack", nil)
	if err != nil {
		t.Fatalf("deriveManifest stack: %v", err)
	}
	if sd.xf.Info.WebPort != "${APP_PORT}" || !sd.xf.Info.WebHTTPS {
		t.Fatalf("stack web = %q https=%v, want ${APP_PORT} true", sd.xf.Info.WebPort, sd.xf.Info.WebHTTPS)
	}
	if sd.xf.Login == nil || sd.xf.Login.User != "${ADMIN_USER}" || sd.xf.Login.Password != "${ADMIN_PASS}" {
		t.Fatalf("stack login = %+v", sd.xf.Login)
	}

	// Invalid web_port values fail fast.
	for _, bad := range []any{true, 0, 70000, "not-a-port"} {
		if _, _, _, err := parseComposeWeb(bad, nil); err == nil {
			t.Errorf("parseComposeWeb(%v) succeeded, want error", bad)
		}
	}
}
