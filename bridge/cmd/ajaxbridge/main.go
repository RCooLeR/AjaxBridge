package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/RCooLeR/AjaxBridge/internal/app"
	"github.com/RCooLeR/AjaxBridge/internal/config"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	cfg := config.FromEnv()
	forwardAddrs := cfg.ForwardAddresses()
	jeedomAccountNames := append([]string(nil), cfg.JeedomAccountNames...)
	healthcheckURL := ""
	healthcheckPath := "/readyz"
	healthcheckTimeout := 3 * time.Second
	healthcheckHTTPAddr := cfg.HTTPAddr
	cliApp := &cli.Command{
		Name:    "ajaxbridge",
		Usage:   "Receive Ajax SIA DC-09 events, maintain alarm state, and expose Prometheus metrics.",
		Version: fmt.Sprintf("%s (commit %s, built %s)", version, commit, date),
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "sia-addr", Value: cfg.SIAListenAddr, Usage: "TCP listen address for SIA DC-09", Destination: &cfg.SIAListenAddr, Sources: cli.EnvVars("AJAXBRIDGE_SIA_ADDR", "AJAX2PROM_SIA_ADDR")},
			&cli.StringFlag{Name: "http-addr", Value: cfg.HTTPAddr, Usage: "HTTP listen address for /metrics", Destination: &cfg.HTTPAddr, Sources: cli.EnvVars("AJAXBRIDGE_HTTP_ADDR", "AJAX2PROM_HTTP_ADDR")},
			&cli.StringFlag{Name: "http-auth-token", Value: cfg.HTTPAuthToken, Usage: "Optional Bearer token protecting /admin, /api/admin/*, and control routes", Destination: &cfg.HTTPAuthToken, Sources: cli.EnvVars("AJAXBRIDGE_HTTP_AUTH_TOKEN")},
			&cli.StringFlag{Name: "http-auth-token-file", Value: cfg.HTTPAuthTokenFile, Usage: "Optional file containing the HTTP Bearer auth token", Destination: &cfg.HTTPAuthTokenFile, Sources: cli.EnvVars("AJAXBRIDGE_HTTP_AUTH_TOKEN_FILE")},
			&cli.StringFlag{Name: "devices-path", Value: cfg.DevicesPath, Usage: "Path to optional device catalog JSON file; empty disables loading", Destination: &cfg.DevicesPath, Sources: cli.EnvVars("AJAXBRIDGE_DEVICES_PATH", "AJAX2PROM_DEVICES_PATH")},
			&cli.StringSliceFlag{Name: "forward-addr", Value: forwardAddrs, Usage: "Optional upstream SIA TCP address. Repeat flag or use comma-separated AJAXBRIDGE_FORWARD_ADDR for multiple receivers.", Destination: &forwardAddrs, Sources: cli.EnvVars("AJAXBRIDGE_FORWARD_ADDR", "AJAX2PROM_FORWARD_ADDR")},
			&cli.DurationFlag{Name: "forward-timeout", Value: cfg.ForwardTimeout, Usage: "Timeout for forwarding one SIA frame upstream", Destination: &cfg.ForwardTimeout, Sources: cli.EnvVars("AJAXBRIDGE_FORWARD_TIMEOUT", "AJAX2PROM_FORWARD_TIMEOUT")},
			&cli.BoolFlag{Name: "forward-require-ack", Value: cfg.ForwardRequireACK, Usage: "Return NAK to Ajax if upstream SIA receiver does not ACK", Destination: &cfg.ForwardRequireACK, Sources: cli.EnvVars("AJAXBRIDGE_FORWARD_REQUIRE_ACK", "AJAX2PROM_FORWARD_REQUIRE_ACK")},
			&cli.StringFlag{Name: "mqtt-broker", Value: cfg.MQTTBroker, Usage: "Optional MQTT broker URL for Home Assistant, for example tcp://homeassistant.local:1883", Destination: &cfg.MQTTBroker, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_BROKER", "AJAX2PROM_MQTT_BROKER")},
			&cli.StringFlag{Name: "mqtt-username", Value: cfg.MQTTUsername, Usage: "MQTT username", Destination: &cfg.MQTTUsername, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_USERNAME", "AJAX2PROM_MQTT_USERNAME")},
			&cli.StringFlag{Name: "mqtt-password", Value: cfg.MQTTPassword, Usage: "MQTT password", Destination: &cfg.MQTTPassword, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_PASSWORD", "AJAX2PROM_MQTT_PASSWORD")},
			&cli.StringFlag{Name: "mqtt-client-id", Value: cfg.MQTTClientID, Usage: "MQTT client ID", Destination: &cfg.MQTTClientID, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_CLIENT_ID", "AJAX2PROM_MQTT_CLIENT_ID")},
			&cli.StringFlag{Name: "mqtt-topic-prefix", Value: cfg.MQTTTopicPrefix, Usage: "MQTT state topic prefix", Destination: &cfg.MQTTTopicPrefix, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_TOPIC_PREFIX", "AJAX2PROM_MQTT_TOPIC_PREFIX")},
			&cli.BoolFlag{Name: "mqtt-discovery", Value: cfg.MQTTDiscovery, Usage: "Publish Home Assistant MQTT discovery configs", Destination: &cfg.MQTTDiscovery, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_DISCOVERY", "AJAX2PROM_MQTT_DISCOVERY")},
			&cli.StringFlag{Name: "mqtt-discovery-prefix", Value: cfg.MQTTDiscoveryPrefix, Usage: "Home Assistant MQTT discovery prefix", Destination: &cfg.MQTTDiscoveryPrefix, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_DISCOVERY_PREFIX", "AJAX2PROM_MQTT_DISCOVERY_PREFIX")},
			&cli.DurationFlag{Name: "mqtt-timeout", Value: cfg.MQTTTimeout, Usage: "MQTT connect and publish timeout", Destination: &cfg.MQTTTimeout, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_TIMEOUT", "AJAX2PROM_MQTT_TIMEOUT")},
			&cli.BoolFlag{Name: "mqtt-retain", Value: cfg.MQTTRetain, Usage: "Retain MQTT state messages", Destination: &cfg.MQTTRetain, Sources: cli.EnvVars("AJAXBRIDGE_MQTT_RETAIN", "AJAX2PROM_MQTT_RETAIN")},
			&cli.BoolFlag{Name: "jeedom-enabled", Value: cfg.JeedomEnabled, Usage: "Enable read-only Jeedom MQTT input", Destination: &cfg.JeedomEnabled, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_ENABLED")},
			&cli.StringFlag{Name: "jeedom-event-topic", Value: cfg.JeedomEventTopic, Usage: "Jeedom MQTT event subscription topic", Destination: &cfg.JeedomEventTopic, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_EVENT_TOPIC")},
			&cli.StringFlag{Name: "jeedom-discovery-topic", Value: cfg.JeedomDiscoveryTopic, Usage: "Jeedom MQTT eqLogic discovery subscription topic", Destination: &cfg.JeedomDiscoveryTopic, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_DISCOVERY_TOPIC")},
			&cli.StringFlag{Name: "jeedom-state-topic-prefix", Value: cfg.JeedomStateTopicPrefix, Usage: "MQTT topic prefix for normalized Jeedom device state", Destination: &cfg.JeedomStateTopicPrefix, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_STATE_TOPIC_PREFIX")},
			&cli.BoolFlag{Name: "jeedom-discovery", Value: cfg.JeedomDiscovery, Usage: "Publish Home Assistant MQTT discovery for Jeedom values", Destination: &cfg.JeedomDiscovery, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_DISCOVERY")},
			&cli.StringFlag{Name: "jeedom-empty-value-policy", Value: cfg.JeedomEmptyValuePolicy, Usage: "How Jeedom empty values are handled: keep_last or unknown", Destination: &cfg.JeedomEmptyValuePolicy, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_EMPTY_VALUE_POLICY")},
			&cli.BoolFlag{Name: "jeedom-retain-state", Value: cfg.JeedomRetainState, Usage: "Retain normalized Jeedom state messages", Destination: &cfg.JeedomRetainState, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_RETAIN_STATE")},
			&cli.BoolFlag{Name: "jeedom-retain-discovery", Value: cfg.JeedomRetainDiscovery, Usage: "Retain Jeedom Home Assistant discovery configs", Destination: &cfg.JeedomRetainDiscovery, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_RETAIN_DISCOVERY")},
			&cli.StringFlag{Name: "jeedom-store-path", Value: cfg.JeedomStorePath, Usage: "Path to persisted Jeedom command/value cache; empty keeps Jeedom data in memory only", Destination: &cfg.JeedomStorePath, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_STORE_PATH")},
			&cli.StringFlag{Name: "jeedom-sample-dir", Value: cfg.JeedomSampleDir, Usage: "Directory for captured raw Jeedom MQTT sample JSON files; empty disables capture", Destination: &cfg.JeedomSampleDir, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_SAMPLE_DIR")},
			&cli.BoolFlag{Name: "jeedom-discover-unlinked", Value: cfg.JeedomDiscoverUnlinked, Usage: "Publish HA discovery for Jeedom devices that are not linked to SIA catalog devices", Destination: &cfg.JeedomDiscoverUnlinked, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_DISCOVER_UNLINKED")},
			&cli.StringSliceFlag{Name: "jeedom-account-name", Value: jeedomAccountNames, Usage: "Jeedom device name(s) that represent the Ajax/SIA account, for example Будинок. Repeat flag or use comma-separated AJAXBRIDGE_JEEDOM_ACCOUNT_NAMES.", Destination: &jeedomAccountNames, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_ACCOUNT_NAMES")},
			&cli.BoolFlag{Name: "jeedom-controls-enabled", Value: cfg.JeedomControlsEnabled, Usage: "Enable allowlisted Jeedom on/off controls through HTTP and MQTT switch commands", Destination: &cfg.JeedomControlsEnabled, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_CONTROLS_ENABLED")},
			&cli.StringFlag{Name: "jeedom-set-topic-prefix", Value: cfg.JeedomSetTopicPrefix, Usage: "Jeedom MQTT command topic prefix, usually jeedom/cmd/set", Destination: &cfg.JeedomSetTopicPrefix, Sources: cli.EnvVars("AJAXBRIDGE_JEEDOM_SET_TOPIC_PREFIX")},
			&cli.StringFlag{Name: "notifications-path", Value: cfg.NotificationsPath, Usage: "Path to notification rules/channels JSON file; empty keeps rules in memory only", Destination: &cfg.NotificationsPath, Sources: cli.EnvVars("AJAXBRIDGE_NOTIFICATIONS_PATH")},
			&cli.StringFlag{Name: "account", Value: cfg.Account, Usage: "Expected Ajax account/object number; empty allows all accounts", Destination: &cfg.Account, Sources: cli.EnvVars("AJAXBRIDGE_ACCOUNT", "AJAX2PROM_ACCOUNT")},
			&cli.StringFlag{Name: "encryption-key", Value: cfg.EncryptionKey, Usage: "AES key as 32/48/64 hex characters or raw 16/24/32 bytes", Destination: &cfg.EncryptionKey, Sources: cli.EnvVars("AJAXBRIDGE_ENCRYPTION_KEY", "AJAX2PROM_ENCRYPTION_KEY")},
			&cli.BoolFlag{Name: "strict-crc", Value: cfg.StrictCRC, Usage: "Reject frames with invalid CRC", Destination: &cfg.StrictCRC, Sources: cli.EnvVars("AJAXBRIDGE_STRICT_CRC", "AJAX2PROM_STRICT_CRC")},
			&cli.DurationFlag{Name: "ping-interval", Value: cfg.PingInterval, Usage: "Ajax monitoring station ping interval", Destination: &cfg.PingInterval, Sources: cli.EnvVars("AJAXBRIDGE_PING_INTERVAL", "AJAX2PROM_PING_INTERVAL")},
			&cli.DurationFlag{Name: "offline-grace", Value: cfg.OfflineGrace, Usage: "Grace window before account is marked offline", Destination: &cfg.OfflineGrace, Sources: cli.EnvVars("AJAXBRIDGE_OFFLINE_GRACE", "AJAX2PROM_OFFLINE_GRACE")},
			&cli.DurationFlag{Name: "read-timeout", Value: cfg.ReadTimeout, Usage: "Per-connection SIA read timeout", Destination: &cfg.ReadTimeout, Sources: cli.EnvVars("AJAXBRIDGE_READ_TIMEOUT", "AJAX2PROM_READ_TIMEOUT")},
			&cli.StringFlag{Name: "log-level", Value: cfg.LogLevel, Usage: "Log level: trace, debug, info, warn, error", Destination: &cfg.LogLevel, Sources: cli.EnvVars("AJAXBRIDGE_LOG_LEVEL", "AJAX2PROM_LOG_LEVEL")},
			&cli.BoolFlag{Name: "log-pretty", Value: cfg.LogPretty, Usage: "Enable console log output", Destination: &cfg.LogPretty, Sources: cli.EnvVars("AJAXBRIDGE_LOG_PRETTY", "AJAX2PROM_LOG_PRETTY")},
		},
		Action: func(ctx context.Context, _ *cli.Command) error {
			cfg.SIAForwardAddrs = forwardAddrs
			cfg.JeedomAccountNames = jeedomAccountNames
			logger, err := configureLogger(cfg)
			if err != nil {
				return err
			}
			return app.Run(ctx, cfg, logger)
		},
		Commands: []*cli.Command{
			{
				Name:  "healthcheck",
				Usage: "Probe the local HTTP readiness endpoint and exit non-zero on failure.",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "url", Usage: "Full healthcheck URL to probe", Destination: &healthcheckURL},
					&cli.StringFlag{Name: "http-addr", Value: cfg.HTTPAddr, Usage: "HTTP listen address used to derive the probe URL when --url is not set", Destination: &healthcheckHTTPAddr, Sources: cli.EnvVars("AJAXBRIDGE_HTTP_ADDR", "AJAX2PROM_HTTP_ADDR")},
					&cli.StringFlag{Name: "path", Value: healthcheckPath, Usage: "HTTP path to probe when --url is not set", Destination: &healthcheckPath},
					&cli.DurationFlag{Name: "timeout", Value: healthcheckTimeout, Usage: "HTTP probe timeout", Destination: &healthcheckTimeout},
				},
				Action: func(ctx context.Context, _ *cli.Command) error {
					probeURL, err := resolveHealthcheckURL(healthcheckURL, healthcheckHTTPAddr, healthcheckPath)
					if err != nil {
						return err
					}
					return runHealthcheck(ctx, probeURL, healthcheckTimeout)
				},
			},
		},
	}

	if err := cliApp.Run(context.Background(), os.Args); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func configureLogger(cfg config.Config) (zerolog.Logger, error) {
	level, err := zerolog.ParseLevel(cfg.LogLevel)
	if err != nil {
		return zerolog.Logger{}, err
	}
	zerolog.SetGlobalLevel(level)
	if cfg.LogPretty {
		log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.RFC3339, NoColor: true})
	}
	return log.With().Timestamp().Logger(), nil
}

func runHealthcheck(ctx context.Context, probeURL string, timeout time.Duration) error {
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("healthcheck %s returned HTTP %d", probeURL, resp.StatusCode)
	}
	return nil
}

func resolveHealthcheckURL(rawURL, httpAddr, path string) (string, error) {
	if rawURL != "" {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return "", err
		}
		if parsed.Scheme == "" || parsed.Host == "" {
			return "", fmt.Errorf("healthcheck URL must include scheme and host: %q", rawURL)
		}
		return parsed.String(), nil
	}

	normalizedPath := path
	if normalizedPath == "" {
		normalizedPath = "/readyz"
	}
	if !strings.HasPrefix(normalizedPath, "/") {
		normalizedPath = "/" + normalizedPath
	}

	host, port, err := splitHTTPAddr(httpAddr)
	if err != nil {
		return "", err
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return (&url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(host, port),
		Path:   normalizedPath,
	}).String(), nil
}

func splitHTTPAddr(addr string) (string, string, error) {
	if addr == "" {
		return "", "", fmt.Errorf("http address is empty")
	}
	if strings.HasPrefix(addr, ":") {
		return "", strings.TrimPrefix(addr, ":"), nil
	}

	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		return host, port, nil
	}

	if !strings.Contains(addr, ":") {
		return "", "", fmt.Errorf("http address must include a port: %q", addr)
	}
	return "", "", fmt.Errorf("invalid http address %q: %w", addr, err)
}
