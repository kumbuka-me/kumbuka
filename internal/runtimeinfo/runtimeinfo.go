// Package runtimeinfo maps deployment-owned process configuration to administrator-safe presentation data.
package runtimeinfo

import (
	"strconv"
	"strings"
	"time"

	"github.com/kumbuka-me/kumbuka/internal/cli"
	"github.com/kumbuka-me/kumbuka/internal/webview"
)

// New returns administrator-safe runtime information for the active deployment.
func New(cfg cli.Flags, encryptionKeyConfigured bool) webview.RuntimeInfo {
	return webview.RuntimeInfo{
		ApplicationListenAddress:           cfg.Server.ListenAddress,
		ManagementListenAddress:            cfg.Server.ManagementListenAddress,
		RoutePrefix:                        cfg.Server.RoutePrefix,
		PublicURL:                          cfg.Server.PublicURL,
		PDFURL:                             cfg.PDFURL,
		ReadOnly:                           cfg.ReadOnly,
		UserRegistrationOverrideConfigured: cfg.Authentication.AllowRegistrationOverride != nil,
		AllowUserRegistrationOverride:      cfg.Authentication.AllowRegistrationOverride != nil && *cfg.Authentication.AllowRegistrationOverride,
		AuthModeOverride:                   cfg.AuthenticationModeOverride(),
		OIDCIssuerOverride:                 cfg.OIDC.Issuer,
		OIDCClientIDOverride:               cfg.OIDC.ClientID,
		TrustedUsernameHeadersOverride:     cfg.Proxy.UsernameHeaders,
		TrustedEmailHeadersOverride:        cfg.Proxy.EmailHeaders,
		TrustedDisplayNameHeadersOverride:  cfg.Proxy.DisplayNameHeaders,
		TrustedGroupHeadersOverride:        cfg.Proxy.GroupHeaders,
		TrustedAdminGroupOverride:          cfg.TrustedAdminGroup,
		OIDCGroupClaimOverride:             cfg.OIDC.GroupClaim,
		OIDCAdminGroupOverride:             cfg.OIDCAdminGroup,
		OIDCClientSecretConfigured:         !cfg.OIDC.ClientSecret.Reveal().IsZero(),
		OIDCSessionSecretConfigured:        len(cfg.OIDC.SessionSecret.Reveal()) >= 32,
		EncryptionKeyConfigured:            encryptionKeyConfigured,
		LocalLoginEnabled:                  cfg.Authentication.LocalLogin,
		ThemeDirectory:                     cfg.ThemeDirectory,
		PluginUpdateCheckInterval:          pluginUpdateCheckIntervalLabel(cfg.PluginUpdateCheckInterval),
		PerformanceDiagnostics:             cfg.Observability.PerformanceDiagnostics,
		ManagedConfiguration:               managedConfiguration(cfg, encryptionKeyConfigured),
	}
}

// managedConfiguration returns deployment-owned configuration using only administrator-safe values.
func managedConfiguration(cfg cli.Flags, encryptionKeyConfigured bool) []webview.ManagedConfigurationGroup {
	return []webview.ManagedConfigurationGroup{
		{
			Name: "Server",
			Items: []webview.ManagedConfigurationItem{
				managedConfigurationItem(cfg, "Listen address", "listen-address", cfg.Server.ListenAddress),
				managedConfigurationItem(cfg, "Database URL", "database-url", configuredLabel(!cfg.Database.URL.Reveal().IsZero())),
				managedConfigurationItem(cfg, "Management listen address", "management-listen-address", cfg.Server.ManagementListenAddress),
				managedConfigurationItem(cfg, "Database max connections", "database-max-conns", databaseConnectionCountLabel(cfg.Database.MaxConns)),
				managedConfigurationItem(cfg, "Database minimum idle connections", "database-min-idle-conns", databaseConnectionCountLabel(cfg.Database.MinIdleConns)),
				managedConfigurationItem(cfg, "Route prefix", "route-prefix", cfg.Server.RoutePrefix),
				managedConfigurationItem(cfg, "Public URL", "public-url", cfg.Server.PublicURL),
				managedConfigurationItem(cfg, "PDF URL override", "pdf-url", configuredValue(cfg.PDFURL)),
				managedConfigurationItem(cfg, "Plugin update checks", "plugin-update-check-interval", pluginUpdateCheckIntervalLabel(cfg.PluginUpdateCheckInterval)),
				managedConfigurationItem(cfg, "Allow new users override", "allow-user-registration", optionalBoolLabel(cfg.Authentication.AllowRegistrationOverride)),
				managedConfigurationItem(cfg, "Read-only mode", "read-only", enabledLabel(cfg.ReadOnly)),
				managedConfigurationItem(cfg, "Prometheus metrics", "disable-metrics", enabledLabel(!cfg.Observability.DisableMetrics)),
				managedConfigurationItem(cfg, "Local recovery login", "local-login", enabledLabel(cfg.Authentication.LocalLogin)),
				managedConfigurationItem(cfg, "Theme directory", "theme-directory", configuredValue(cfg.ThemeDirectory)),
			},
		},
		{
			Name: "Authentication and secrets",
			Items: []webview.ManagedConfigurationItem{
				managedConfigurationItem(cfg, "Authentication mode override", "auth-mode", configuredValue(string(cfg.AuthenticationModeOverride()))),
				managedConfigurationItem(cfg, "Trusted username headers", "trusted-username-headers", stringSliceLabel(cfg.Proxy.UsernameHeaders)),
				managedConfigurationItem(cfg, "Trusted email headers", "trusted-email-headers", stringSliceLabel(cfg.Proxy.EmailHeaders)),
				managedConfigurationItem(cfg, "Trusted display-name headers", "trusted-display-name-headers", stringSliceLabel(cfg.Proxy.DisplayNameHeaders)),
				managedConfigurationItem(cfg, "Trusted group headers", "trusted-group-headers", stringSliceLabel(cfg.Proxy.GroupHeaders)),
				managedConfigurationItem(cfg, "Trusted administrator group", "trusted-admin-group", configuredValue(cfg.TrustedAdminGroup)),
				managedConfigurationItem(cfg, "OIDC issuer override", "oidc-issuer", configuredValue(cfg.OIDC.Issuer)),
				managedConfigurationItem(cfg, "OIDC client ID override", "oidc-client-id", configuredValue(cfg.OIDC.ClientID)),
				managedConfigurationItem(cfg, "OIDC group claim override", "oidc-group-claim", configuredValue(cfg.OIDC.GroupClaim)),
				managedConfigurationItem(cfg, "OIDC administrator group override", "oidc-admin-group", configuredValue(cfg.OIDCAdminGroup)),
				managedConfigurationItem(cfg, "OIDC client secret", "oidc-client-secret", configuredLabel(!cfg.OIDC.ClientSecret.Reveal().IsZero())),
				managedConfigurationItem(cfg, "OIDC session secret", "oidc-session-secret", configuredLabel(len(cfg.OIDC.SessionSecret.Reveal()) >= 32)),
				managedConfigurationItem(cfg, "Application encryption key", "encryption-key", configuredLabel(encryptionKeyConfigured)),
			},
		},
		{
			Name: "Logging",
			Items: []webview.ManagedConfigurationItem{
				managedConfigurationItem(cfg, "Log format", "log-format", string(cfg.Logging.Format)),
				managedConfigurationItem(cfg, "Debug logging", "debug", enabledLabel(cfg.Logging.Debug)),
				managedConfigurationItem(cfg, "Performance diagnostics", "performance-diagnostics", enabledLabel(cfg.Observability.PerformanceDiagnostics)),
				managedConfigurationItem(cfg, "Access log", "access-log", enabledLabel(cfg.Logging.AccessLog)),
			},
		},
	}
}

// managedConfigurationItem builds one safe deployment configuration row and source label.
func managedConfigurationItem(cfg cli.Flags, name, flagName, value string) webview.ManagedConfigurationItem {
	return webview.ManagedConfigurationItem{
		Name:   name,
		Value:  value,
		Source: cfg.Overrides[flagName].Origin.String(),
	}
}

// databaseConnectionCountLabel formats an explicit pool connection count or reports pgxpool-managed sizing.
func databaseConnectionCountLabel(count int32) string {
	if count <= 0 {
		return "Automatic"
	}

	return strconv.FormatInt(int64(count), 10)
}

// configuredValue returns a readable label for an optional non-secret deployment value.
func configuredValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "Not configured"
	}

	return value
}

// configuredLabel reports whether a secret or sensitive deployment value is available.
func configuredLabel(configured bool) string {
	if configured {
		return "Configured"
	}

	return "Not configured"
}

// enabledLabel reports a boolean deployment setting in administrator-facing language.
func enabledLabel(enabled bool) string {
	if enabled {
		return "Enabled"
	}

	return "Disabled"
}

// optionalBoolLabel reports an optional boolean deployment override.
func optionalBoolLabel(value *bool) string {
	if value == nil {
		return "Not configured"
	}

	return enabledLabel(*value)
}

// stringSliceLabel formats a deployment-owned string list without exposing hidden values.
func stringSliceLabel(values []string) string {
	if len(values) == 0 {
		return "Not configured"
	}

	return strings.Join(values, ", ")
}

// pluginUpdateCheckIntervalLabel formats the deployment plugin update interval for administrator display.
func pluginUpdateCheckIntervalLabel(interval time.Duration) string {
	if interval <= 0 {
		return "Disabled"
	}

	label := interval.String()
	if interval >= time.Minute && interval%time.Minute == 0 {
		return strings.TrimSuffix(label, "0s")
	}

	return label
}
