// prodcomposevalidate checks the rendered production Compose model for the
// network-isolation, image-pinning, resource-cap, and proxy-trust invariants
// required for the lenaskitchen.app VPS deployment.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type composeConfig struct {
	Services map[string]serviceConfig `json:"services"`
	Networks map[string]networkConfig `json:"networks"`
	Secrets  map[string]secretConfig  `json:"secrets"`
}

type serviceConfig struct {
	Image       string                     `json:"image"`
	Build       json.RawMessage            `json:"build"`
	Ports       []json.RawMessage          `json:"ports"`
	Expose      []json.RawMessage          `json:"expose"`
	Networks    map[string]json.RawMessage `json:"networks"`
	Environment map[string]string          `json:"environment"`
	Secrets     []secretMount              `json:"secrets"`
	Volumes     []volumeMount              `json:"volumes"`
	SecurityOpt []string                   `json:"security_opt"`
	CapDrop     []string                   `json:"cap_drop"`
	CapAdd      []string                   `json:"cap_add"`
	ReadOnly    bool                       `json:"read_only"`
	Tmpfs       []string                   `json:"tmpfs"`
	Deploy      deployConfig               `json:"deploy"`
}

type deployConfig struct {
	Resources struct {
		Limits struct {
			CPUs   float64 `json:"cpus"`
			Memory string  `json:"memory"`
			PIDs   int     `json:"pids"`
		} `json:"limits"`
	} `json:"resources"`
}

type networkConfig struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
	IPAM     struct {
		Config []struct {
			Subnet string `json:"subnet"`
		} `json:"config"`
	} `json:"ipam"`
}

type networkAttachment struct {
	IPv4Address string   `json:"ipv4_address"`
	Aliases     []string `json:"aliases"`
}

type volumeMount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

type secretMount struct {
	Source string `json:"source"`
	Target string `json:"target"`
	UID    string `json:"uid"`
	GID    string `json:"gid"`
	Mode   string `json:"mode"`
}

type secretConfig struct {
	File string `json:"file"`
}

func main() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fatal("read rendered compose config: " + err.Error())
	}
	var cfg composeConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		fatal("parse rendered compose config: " + err.Error())
	}

	errs := validate(cfg)
	if len(errs) != 0 {
		fmt.Fprintln(os.Stderr, "production compose validation failed:")
		for _, err := range errs {
			fmt.Fprintln(os.Stderr, "  - "+err)
		}
		os.Exit(1)
	}
	fmt.Printf("production compose validation passed (%d services)\n", len(cfg.Services))
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}

func validate(cfg composeConfig) []string {
	var errs []string
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Sprintf(format, args...))
	}

	wantServices := []string{"api", "caddy", "db", "db-grant", "db-migrate", "web"}
	for _, name := range wantServices {
		if _, ok := cfg.Services[name]; !ok {
			fail("required service %q is absent", name)
		}
	}
	for name := range cfg.Services {
		if !contains(wantServices, name) {
			fail("service %q is not part of the minimal production launch stack", name)
		}
	}
	if len(errs) != 0 {
		return errs
	}

	for name, svc := range cfg.Services {
		if len(svc.Ports) != 0 {
			fail("service %q publishes host ports; only the central VPS Caddy may be public", name)
		}
		if name != "caddy" && len(svc.Expose) != 0 {
			fail("service %q uses expose; production services are reached through service discovery", name)
		}
	}

	requireNetworks := func(service string, want ...string) {
		got := keys(cfg.Services[service].Networks)
		if !sameStrings(got, want) {
			fail("service %q networks are %v; want exactly %v", service, got, want)
		}
	}
	requireNetworks("db", "default")
	requireNetworks("db-migrate", "default")
	requireNetworks("db-grant", "default")
	requireNetworks("api", "app", "default")
	requireNetworks("web", "app")
	requireNetworks("caddy", "app", "edge")

	for name, svc := range cfg.Services {
		if name != "caddy" {
			if _, ok := svc.Networks["edge"]; ok {
				fail("service %q joins lena2-edge; only lena2-caddy may be visible to sibling applications", name)
			}
		}
	}

	edge, ok := cfg.Networks["edge"]
	if !ok {
		fail("network %q is absent", "edge")
	} else {
		if edge.Name != "lena2-edge" || !edge.External {
			fail("edge network must be the external network named lena2-edge (got name=%q external=%t)", edge.Name, edge.External)
		}
		if len(edge.IPAM.Config) != 0 {
			fail("external lena2-edge network must not inherit compose-managed ipam config")
		}
	}
	app, ok := cfg.Networks["app"]
	if !ok {
		fail("network %q is absent", "app")
	}

	caddy := cfg.Services["caddy"]
	api := cfg.Services["api"]

	if got := exposeValues(caddy.Expose); !sameStrings(got, []string{"80"}) {
		fail("caddy expose values are %v; want exactly [80]", got)
	}

	caddyApp := attachment(caddy.Networks["app"])
	caddyEdge := attachment(caddy.Networks["edge"])
	if caddyApp.IPv4Address == "" || caddyEdge.IPv4Address == "" {
		fail("caddy must have pinned ipv4_address values on both app and edge networks")
	}
	appIP, appIPErr := netip.ParseAddr(caddyApp.IPv4Address)
	edgeIP, edgeIPErr := netip.ParseAddr(caddyEdge.IPv4Address)
	if appIPErr != nil || !appIP.Is4() {
		fail("caddy app ipv4_address %q is not a valid IPv4 address", caddyApp.IPv4Address)
	}
	if edgeIPErr != nil || !edgeIP.Is4() {
		fail("caddy edge ipv4_address %q is not a valid IPv4 address", caddyEdge.IPv4Address)
	}
	if appIPErr == nil && edgeIPErr == nil && appIP == edgeIP {
		fail("caddy app and edge pinned addresses must differ")
	}
	if !contains(caddyEdge.Aliases, "lena2-caddy") {
		fail("caddy edge aliases are %v; must contain lena2-caddy", caddyEdge.Aliases)
	}

	if len(app.IPAM.Config) == 1 && appIPErr == nil {
		subnet, err := netip.ParsePrefix(app.IPAM.Config[0].Subnet)
		if err != nil {
			fail("app network subnet %q is invalid: %v", app.IPAM.Config[0].Subnet, err)
		} else if !subnet.Contains(appIP) {
			fail("caddy app address %s is outside app subnet %s", appIP, subnet)
		}
	} else if len(app.IPAM.Config) != 1 {
		fail("app network must define exactly one pinned subnet")
	}

	requireImagePin := func(service, repo string) {
		if err := immutableImageError(cfg.Services[service].Image, repo); err != nil {
			fail("service %q image: %v", service, err)
		}
		if len(cfg.Services[service].Build) != 0 && string(cfg.Services[service].Build) != "null" {
			fail("service %q still has a build stanza; production must deploy prebuilt images", service)
		}
	}
	requireImagePin("api", "ghcr.io/jradams472/lena2-api")
	requireImagePin("web", "ghcr.io/jradams472/lena2-web")

	requireLimits := func(service string, memory uint64, cpus float64, pids int) {
		limits := cfg.Services[service].Deploy.Resources.Limits
		gotMemory, err := strconv.ParseUint(limits.Memory, 10, 64)
		if err != nil || gotMemory != memory {
			fail("service %q memory limit is %q; want %d bytes", service, limits.Memory, memory)
		}
		if limits.CPUs != cpus {
			fail("service %q cpu limit is %v; want %v", service, limits.CPUs, cpus)
		}
		if pids != 0 && limits.PIDs != pids {
			fail("service %q pids limit is %d; want %d", service, limits.PIDs, pids)
		}
	}
	requireLimits("db", 512*1024*1024, 0.5, 0)
	requireLimits("api", 384*1024*1024, 0.75, 256)
	requireLimits("web", 256*1024*1024, 0.5, 256)
	requireLimits("caddy", 64*1024*1024, 0.25, 0)

	requireHardening := func(service string) {
		svc := cfg.Services[service]
		if !contains(svc.SecurityOpt, "no-new-privileges:true") {
			fail("service %q must keep no-new-privileges:true", service)
		}
		if !contains(svc.CapDrop, "ALL") {
			fail("service %q must keep cap_drop ALL", service)
		}
		if !svc.ReadOnly {
			fail("service %q must keep a read-only root filesystem", service)
		}
		if !contains(svc.Tmpfs, "/tmp") {
			fail("service %q must keep tmpfs /tmp", service)
		}
	}
	requireHardening("api")
	requireHardening("web")
	requireHardening("caddy")
	if len(api.CapAdd) != 0 || len(cfg.Services["web"].CapAdd) != 0 {
		fail("api and web must not add Linux capabilities")
	}
	if !sameStrings(caddy.CapAdd, []string{"NET_BIND_SERVICE"}) {
		fail("caddy capabilities are %v; want exactly NET_BIND_SERVICE", caddy.CapAdd)
	}
	if !hasVolumeTarget(caddy.Volumes, "/data") || !hasVolumeTarget(caddy.Volumes, "/config") {
		fail("caddy must keep writable /data and /config volumes on its read-only filesystem")
	}

	if api.Environment["LENA_ENV"] != "production" {
		fail("api LENA_ENV is %q; want production", api.Environment["LENA_ENV"])
	}
	for _, key := range []string{
		"LENA_RECIPE_SCAN_IMPORT_ENABLED",
		"LENA_NUTRITION_OCR_ENABLED",
	} {
		if api.Environment[key] != "false" {
			fail("api %s is %q; production must explicitly keep it false", key, api.Environment[key])
		}
	}
	for _, key := range []string{
		"LENA_OCR_SERVICE_URL",
		"LENA_OLLAMA_URL",
		"LENA_AI_PROVIDER",
		"LENA_DISCORD_CLIENT_ID",
		"LENA_DISCORD_CLIENT_SECRET",
		"LENA_MICROSOFT_CLIENT_ID",
		"LENA_MICROSOFT_CLIENT_SECRET",
		"LENA_FACEBOOK_CLIENT_ID",
		"LENA_FACEBOOK_CLIENT_SECRET",
	} {
		if api.Environment[key] != "" {
			fail("api %s must be blank in the production launch stack", key)
		}
	}
	if len(api.Environment["LENA_SESSION_SECRET"]) < 32 {
		fail("api LENA_SESSION_SECRET must be present and at least 32 characters in the rendered production config")
	}
	if api.Environment["LENA_GOOGLE_CLIENT_ID"] == "" || api.Environment["LENA_AUTH_AUDIENCES"] == "" {
		fail("api Google client id/audiences must be present in the rendered production config")
	}
	validateCORS(api.Environment["LENA_CORS_ALLOWED_ORIGINS"], &errs)

	outerCIDRs, outerErrs := parseCaddyTrustedProxies(caddy.Environment["LENA_OUTER_PROXY_CIDRS"])
	errs = append(errs, outerErrs...)
	if len(outerCIDRs) == 0 {
		fail("caddy LENA_OUTER_PROXY_CIDRS must name the exact outer proxy address")
	}
	if edgeIPErr == nil {
		edgeHost := edgeIP.String() + "/32"
		if contains(outerCIDRs, edgeHost) {
			fail("caddy trusted proxy list must name the outer AdamsPNW proxy, not lena2-caddy itself")
		}
	}

	if len(outerCIDRs) != 0 && appIPErr == nil {
		want := map[string]bool{appIP.String() + "/32": true}
		for _, cidr := range outerCIDRs {
			want[cidr] = true
		}
		got := map[string]bool{}
		for _, cidr := range strings.Split(api.Environment["LENA_TRUSTED_PROXY_CIDRS"], ",") {
			cidr = strings.TrimSpace(cidr)
			if cidr != "" {
				got[cidr] = true
				if !isHostPrefix(cidr) {
					fail("api trusted proxy %q is not an exact host prefix", cidr)
				}
			}
		}
		if !sameSet(got, want) {
			fail("api LENA_TRUSTED_PROXY_CIDRS are %v; want exactly %v", sortedKeys(got), sortedKeys(want))
		}
	}

	validateAppleSecretWiring(cfg, api, &errs)
	return errs
}

var commitTagPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

func immutableImageError(ref, repo string) error {
	if ref == "" {
		return fmt.Errorf("image reference is empty")
	}
	if !strings.HasPrefix(ref, repo+":") && !strings.HasPrefix(ref, repo+"@sha256:") {
		return fmt.Errorf("%q does not use required repository %q", ref, repo)
	}
	if strings.Contains(ref, "@sha256:") {
		digest := strings.TrimPrefix(ref, repo+"@sha256:")
		if matched, _ := regexp.MatchString(`^[0-9a-f]{64}$`, digest); matched {
			return nil
		}
		return fmt.Errorf("%q does not pin a full lowercase sha256 digest", ref)
	}
	tag := strings.TrimPrefix(ref, repo+":")
	if tag == ref || tag == "latest" || !commitTagPattern.MatchString(tag) {
		return fmt.Errorf("%q must use an immutable lowercase commit-sha tag or digest, not a mutable/release tag", ref)
	}
	return nil
}

func parseCaddyTrustedProxies(raw string) ([]string, []string) {
	var errs []string
	if strings.Contains(raw, ",") {
		errs = append(errs, "caddy LENA_OUTER_PROXY_CIDRS must be space-separated for trusted_proxies static, not comma-separated")
	}
	var out []string
	for _, field := range strings.Fields(raw) {
		if field == "private_ranges" {
			errs = append(errs, "caddy must not trust private_ranges in production")
			continue
		}
		if !isHostPrefix(field) {
			errs = append(errs, fmt.Sprintf("caddy trusted proxy %q is not an exact host prefix", field))
			continue
		}
		out = append(out, field)
	}
	return out, errs
}

func isHostPrefix(raw string) bool {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		return false
	}
	return prefix.Bits() == prefix.Addr().BitLen()
}

func validateCORS(raw string, errs *[]string) {
	if raw == "" {
		*errs = append(*errs, "api LENA_CORS_ALLOWED_ORIGINS must be explicit in production")
		return
	}
	for _, origin := range strings.Split(raw, ",") {
		origin = strings.TrimSpace(origin)
		if !strings.HasPrefix(origin, "https://") {
			*errs = append(*errs, fmt.Sprintf("production CORS origin %q is not https", origin))
		}
		lower := strings.ToLower(origin)
		if strings.Contains(lower, "localhost") || strings.Contains(lower, "127.0.0.1") || strings.Contains(lower, "[::1]") {
			*errs = append(*errs, fmt.Sprintf("production CORS origin %q must not be loopback", origin))
		}
	}
}

func validateAppleSecretWiring(cfg composeConfig, api serviceConfig, errs *[]string) {
	keyFile := api.Environment["LENA_APPLE_PRIVATE_KEY_FILE"]
	_, secretDefined := cfg.Secrets["apple_signin_p8"]
	if keyFile == "" && !secretDefined {
		return
	}
	if keyFile == "" {
		*errs = append(*errs, "apple_signin_p8 secret is defined but LENA_APPLE_PRIVATE_KEY_FILE is empty")
		return
	}
	if !secretDefined {
		*errs = append(*errs, "LENA_APPLE_PRIVATE_KEY_FILE is set but the apple_signin_p8 compose secret is absent")
		return
	}
	if cfg.Secrets["apple_signin_p8"].File == "" {
		*errs = append(*errs, "apple_signin_p8 must be file-backed from the host")
	}
	for _, mount := range api.Secrets {
		if mount.Source != "apple_signin_p8" {
			continue
		}
		if mount.Target != keyFile {
			*errs = append(*errs, "apple_signin_p8 must mount at LENA_APPLE_PRIVATE_KEY_FILE")
		}
		if mount.UID != "" || mount.GID != "" || mount.Mode != "" {
			*errs = append(*errs, "apple_signin_p8 must not set uid/gid/mode; Compose ignores them outside Swarm and host-file ownership is authoritative")
		}
		return
	}
	*errs = append(*errs, "apple_signin_p8 must mount at LENA_APPLE_PRIVATE_KEY_FILE")
}

func hasVolumeTarget(volumes []volumeMount, target string) bool {
	for _, volume := range volumes {
		if volume.Target == target {
			return true
		}
	}
	return false
}

func attachment(raw json.RawMessage) networkAttachment {
	var out networkAttachment
	_ = json.Unmarshal(raw, &out)
	return out
}

func exposeValues(raw []json.RawMessage) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		var s string
		if err := json.Unmarshal(item, &s); err == nil {
			out = append(out, s)
			continue
		}
		var n int
		if err := json.Unmarshal(item, &n); err == nil {
			out = append(out, strconv.Itoa(n))
		}
	}
	sort.Strings(out)
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aa := append([]string(nil), a...)
	bb := append([]string(nil), b...)
	sort.Strings(aa)
	sort.Strings(bb)
	for i := range aa {
		if aa[i] != bb[i] {
			return false
		}
	}
	return true
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if !b[key] {
			return false
		}
	}
	return true
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
