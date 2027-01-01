package config

import (
	"context"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/shared"
)

// Config combines all available configuration parts.
type Config struct {
	Commons *shared.Commons `yaml:"-"` // don't use this directly as configuration for a service

	Service Service `yaml:"-"`

	LogLevel string `yaml:"loglevel" env:"OC_LOG_LEVEL;WEB_LOG_LEVEL" desc:"The log level. Valid values are: 'panic', 'fatal', 'error', 'warn', 'info', 'debug', 'trace'." introductionVersion:"1.0.0"`
	Debug    Debug  `yaml:"debug"`

	HTTP HTTP `yaml:"http"`

	Asset Asset  `yaml:"asset"`
	File  string `yaml:"file" env:"WEB_UI_CONFIG_FILE" desc:"Read the OpenCloud Web json based configuration from this path/file. The config file takes precedence over WEB_OPTION_xxx environment variables. See the text description for more details." introductionVersion:"1.0.0"`
	Web   Web    `yaml:"web"`
	Apps  map[string]App

	TokenManager *TokenManager `yaml:"token_manager"`

	GatewayAddress string          `yaml:"gateway_addr" env:"WEB_GATEWAY_GRPC_ADDR" desc:"The bind address of the GRPC service." introductionVersion:"1.0.0"`
	Store          Store           `yaml:"store"`
	Events         Events          `yaml:"events"`
	ClientReload   ClientReload    `yaml:"client_reload"`
	Context        context.Context `yaml:"-"`
}

// Events combines the configuration options for the event bus. The web service uses it to tell
// the web clients about configuration changes.
type Events struct {
	Endpoint             string `yaml:"endpoint" env:"OC_EVENTS_ENDPOINT;WEB_EVENTS_ENDPOINT" desc:"The address of the event system. The event system is the message queuing service. It is used as message broker for the microservice architecture." introductionVersion:"%%NEXT%%"`
	Cluster              string `yaml:"cluster" env:"OC_EVENTS_CLUSTER;WEB_EVENTS_CLUSTER" desc:"The clusterID of the event system. The event system is the message queuing service. It is used as message broker for the microservice architecture. Mandatory when using NATS as event system." introductionVersion:"%%NEXT%%"`
	TLSInsecure          bool   `yaml:"tls_insecure" env:"OC_INSECURE;OC_EVENTS_TLS_INSECURE;WEB_EVENTS_TLS_INSECURE" desc:"Whether to verify the server TLS certificates." introductionVersion:"%%NEXT%%"`
	TLSRootCACertificate string `yaml:"tls_root_ca_certificate" env:"OC_EVENTS_TLS_ROOT_CA_CERTIFICATE;WEB_EVENTS_TLS_ROOT_CA_CERTIFICATE" desc:"The root CA certificate used to validate the server's TLS certificate. If provided WEB_EVENTS_TLS_INSECURE will be seen as false." introductionVersion:"%%NEXT%%"`
	EnableTLS            bool   `yaml:"enable_tls" env:"OC_EVENTS_ENABLE_TLS;WEB_EVENTS_ENABLE_TLS" desc:"Enable TLS for the connection to the events broker. The events broker is the OpenCloud service which receives and delivers events between the services." introductionVersion:"%%NEXT%%"`
	AuthUsername         string `yaml:"username" env:"OC_EVENTS_AUTH_USERNAME;WEB_EVENTS_AUTH_USERNAME" desc:"The username to authenticate with the events broker. The events broker is the OpenCloud service which receives and delivers events between the services." introductionVersion:"%%NEXT%%"`
	AuthPassword         string `yaml:"password" env:"OC_EVENTS_AUTH_PASSWORD;WEB_EVENTS_AUTH_PASSWORD" desc:"The password to authenticate with the events broker. The events broker is the OpenCloud service which receives and delivers events between the services." introductionVersion:"%%NEXT%%"`
}

// ClientReload configures how the web service tells the web clients about a changed
// configuration when it starts.
type ClientReload struct {
	OnChange      bool          `yaml:"on_change" env:"WEB_CLIENT_RELOAD_ON_CHANGE" desc:"Tell the web clients to load the configuration again, or to reload the page, when the web service starts with a configuration or a version that differs from the one before. Set to false to only do this with the 'opencloud web reload-clients' command." introductionVersion:"%%NEXT%%"`
	Delay         time.Duration `yaml:"delay" env:"WEB_CLIENT_RELOAD_DELAY" desc:"How long the web service waits after its start before it tells the web clients about a changed configuration. The waiting time gives the clients time to reconnect after a restart. With several replicas, the clients are only told once all running replicas use the same configuration, e.g. after a rolling update. See the Environment Variable Types description for more details." introductionVersion:"%%NEXT%%"`
	ConfigSpread  time.Duration `yaml:"config_spread" env:"WEB_CLIENT_RELOAD_CONFIG_SPREAD" desc:"The longest random time a web client waits before it loads the configuration again after a change. The random waiting time spreads the requests for config.json, so that not all clients send them at once. As a rule of thumb, use the number of web clients divided by the number of config.json requests per second the installation can handle, e.g. 10000 clients at 300 requests per second need about 35s. 0s makes the clients load it at once. See the Environment Variable Types description for more details." introductionVersion:"%%NEXT%%"`
	PageSpread    time.Duration `yaml:"page_spread" env:"WEB_CLIENT_RELOAD_PAGE_SPREAD" desc:"The longest random time a web client waits before it asks the user to reload the page, e.g. after a new version or changed apps. A reload loads the web client and several API endpoints again, so it costs much more than loading config.json. As a rule of thumb, use the number of web clients divided by the number of page loads per second the installation can handle, e.g. 10000 clients at 50 page loads per second need about 200s. After a new version, also consider the bandwidth: every client downloads the web client again, about 2.5 MB. 0s makes the clients ask at once. See the Environment Variable Types description for more details." introductionVersion:"%%NEXT%%"`
	DynamicSpread bool          `yaml:"dynamic_spread" env:"WEB_CLIENT_RELOAD_DYNAMIC_SPREAD" desc:"Compute the spread from the number of web clients instead of using WEB_CLIENT_RELOAD_CONFIG_SPREAD and WEB_CLIENT_RELOAD_PAGE_SPREAD only. The web service asks the sse service how many sse connections are open and divides that number by WEB_CLIENT_RELOAD_CONFIG_RATE or WEB_CLIENT_RELOAD_PAGE_RATE. The fixed spread stays the minimum, WEB_CLIENT_RELOAD_MAX_SPREAD the maximum. If the sse service doesn't answer, the fixed spread applies." introductionVersion:"%%NEXT%%"`
	ConfigRate    int           `yaml:"config_rate" env:"WEB_CLIENT_RELOAD_CONFIG_RATE" desc:"With WEB_CLIENT_RELOAD_DYNAMIC_SPREAD, the number of config.json requests per second the installation can handle. E.g. 10000 web clients at a rate of 300 get a spread of about 35s." introductionVersion:"%%NEXT%%"`
	PageRate      int           `yaml:"page_rate" env:"WEB_CLIENT_RELOAD_PAGE_RATE" desc:"With WEB_CLIENT_RELOAD_DYNAMIC_SPREAD, the number of page loads per second the installation can handle. A page load loads the web client and several API endpoints. E.g. 10000 web clients at a rate of 50 get a spread of 200s." introductionVersion:"%%NEXT%%"`
	MaxSpread     time.Duration `yaml:"max_spread" env:"WEB_CLIENT_RELOAD_MAX_SPREAD" desc:"With WEB_CLIENT_RELOAD_DYNAMIC_SPREAD, the longest spread the web service computes, so that clients still get a change in reasonable time. 0 or a value above 24h means 30m. See the Environment Variable Types description for more details." introductionVersion:"%%NEXT%%"`
}

// Store configures the NATS JetStream key-value store used to keep runtime managed web settings,
// e.g. the announcement banner.
type Store struct {
	Nodes                []string `yaml:"nodes" env:"OC_PERSISTENT_STORE_NODES;WEB_STORE_NODES" desc:"A list of nodes to access the NATS JetStream store. See the Environment Variable Types description for more details." introductionVersion:"7.4.0"`
	Database             string   `yaml:"database" env:"WEB_STORE_DATABASE" desc:"The bucket name the store should use." introductionVersion:"7.4.0"`
	AuthUsername         string   `yaml:"username" env:"OC_PERSISTENT_STORE_AUTH_USERNAME;WEB_STORE_AUTH_USERNAME" desc:"The username to authenticate with the store." introductionVersion:"7.4.0"`
	AuthPassword         string   `yaml:"password" env:"OC_PERSISTENT_STORE_AUTH_PASSWORD;WEB_STORE_AUTH_PASSWORD" desc:"The password to authenticate with the store." introductionVersion:"7.4.0"`
	EnableTLS            bool     `yaml:"enable_tls" env:"OC_PERSISTENT_STORE_ENABLE_TLS;WEB_STORE_ENABLE_TLS" desc:"Enable TLS for the connection to the store." introductionVersion:"7.4.0"`
	TLSInsecure          bool     `yaml:"tls_insecure" env:"OC_INSECURE;OC_PERSISTENT_STORE_TLS_INSECURE;WEB_STORE_TLS_INSECURE" desc:"Whether to verify the server TLS certificates." introductionVersion:"7.4.0"`
	TLSRootCACertificate string   `yaml:"tls_root_ca_certificate" env:"OC_PERSISTENT_STORE_TLS_ROOT_CA_CERTIFICATE;WEB_STORE_TLS_ROOT_CA_CERTIFICATE" desc:"The root CA certificate used to validate the server's TLS certificate. If provided WEB_STORE_TLS_INSECURE will be seen as false." introductionVersion:"7.4.0"`
}

// Asset defines the available asset configuration.
type Asset struct {
	CorePath   string `yaml:"core_path" env:"WEB_ASSET_CORE_PATH" desc:"Serve OpenCloud Web assets from a path on the filesystem instead of the builtin assets. If not defined, the root directory derives from $OC_BASE_DATA_PATH/web/assets/core" introductionVersion:"1.0.0"`
	ThemesPath string `yaml:"themes_path" env:"OC_ASSET_THEMES_PATH;WEB_ASSET_THEMES_PATH" desc:"Serve OpenCloud themes from a path on the filesystem instead of the builtin assets. If not defined, the root directory derives from $OC_BASE_DATA_PATH/web/assets/themes" introductionVersion:"1.0.0"`
	AppsPath   string `yaml:"apps_path" env:"WEB_ASSET_APPS_PATH" desc:"Serve OpenCloud Web apps assets from a path on the filesystem instead of the builtin assets. If not defined, the root directory derives from $OC_BASE_DATA_PATH/web/assets/apps" introductionVersion:"1.0.0"`
}

// CustomStyle references additional css to be loaded into OpenCloud Web.
type CustomStyle struct {
	Href string `json:"href" yaml:"href"`
}

// CustomScript references an additional script to be loaded into OpenCloud Web.
type CustomScript struct {
	Src   string `json:"src" yaml:"src"`
	Async bool   `json:"async,omitempty" yaml:"async"`
}

// CustomTranslation references a json file for overwriting translations in OpenCloud Web.
type CustomTranslation struct {
	Url string `json:"url" yaml:"url"`
}

// WebConfig defines the available web configuration for a dynamically rendered config.json.
type WebConfig struct {
	Server        string              `json:"server,omitempty" yaml:"server" env:"OC_URL;WEB_UI_CONFIG_SERVER" desc:"URL, where the OpenCloud APIs are reachable for OpenCloud Web." introductionVersion:"1.0.0"`
	Theme         string              `json:"theme,omitempty" yaml:"-"`
	OpenIDConnect OIDC                `json:"openIdConnect,omitempty" yaml:"oidc"`
	Apps          []string            `json:"apps" yaml:"apps" env:"WEB_UI_CORE_APPS" desc:"Allows to override the default list of core apps in OpenCloud Web." introductionVersion:"7.3.0"`
	Applications  []Application       `json:"applications,omitempty" yaml:"applications"`
	ExternalApps  []ExternalApp       `json:"external_apps,omitempty" yaml:"external_apps"`
	Options       Options             `json:"options,omitempty" yaml:"options"`
	Styles        []CustomStyle       `json:"styles,omitempty" yaml:"styles"`
	Scripts       []CustomScript      `json:"scripts,omitempty" yaml:"scripts"`
	Translations  []CustomTranslation `json:"customTranslations,omitempty" yaml:"custom_translations"`
}

// OIDC defines the available oidc configuration
type OIDC struct {
	MetadataURL           string `json:"metadata_url,omitempty" yaml:"metadata_url" env:"WEB_OIDC_METADATA_URL" desc:"URL for the OIDC well-known configuration endpoint. Defaults to the OpenCloud API URL + '/.well-known/openid-configuration'." introductionVersion:"1.0.0"`
	Authority             string `json:"authority,omitempty" yaml:"authority" env:"OC_URL;OC_OIDC_ISSUER;WEB_OIDC_AUTHORITY" desc:"URL of the OIDC issuer. It defaults to URL of the builtin IDP." introductionVersion:"1.0.0"`
	ClientID              string `json:"client_id,omitempty" yaml:"client_id" env:"OC_OIDC_CLIENT_ID;WEB_OIDC_CLIENT_ID" desc:"The OIDC client ID which OpenCloud Web uses. This client needs to be set up in your IDP. Note that this setting has no effect when using the builtin IDP." introductionVersion:"1.0.0"`
	ResponseType          string `json:"response_type,omitempty" yaml:"response_type" env:"WEB_OIDC_RESPONSE_TYPE" desc:"The OIDC response type to use for authentication." introductionVersion:"1.0.0"`
	Scope                 string `json:"scope,omitempty" yaml:"scope" env:"WEB_OIDC_SCOPE" desc:"OIDC scopes to request during authentication to authorize access to user details. Defaults to 'openid profile email'. Values are separated by blank. More example values but not limited to are 'address' or 'phone' etc." introductionVersion:"1.0.0"`
	PostLogoutRedirectURI string `json:"post_logout_redirect_uri,omitempty" yaml:"post_logout_redirect_uri" env:"WEB_OIDC_POST_LOGOUT_REDIRECT_URI" desc:"This value needs to point to a valid and reachable web page. The web client will trigger a redirect to that page directly after the logout action. The default value is empty and redirects to the login page." introductionVersion:"1.0.0"`
}

// Application defines an application for the Web app switcher.
type Application struct {
	Icon   string            `json:"icon,omitempty" yaml:"icon"`
	Target string            `json:"target,omitempty" yaml:"target"`
	Title  map[string]string `json:"title,omitempty" yaml:"title"`
	Menu   string            `json:"menu,omitempty" yaml:"menu"`
	URL    string            `json:"url,omitempty" yaml:"url"`
}

// ExternalApp defines an external web app.
//
//	{
//		"name": "hello",
//		"path": "http://localhost:9105/hello.js",
//		  "config": {
//		    "url": "http://localhost:9105"
//		  }
//	 }
type ExternalApp struct {
	ID      string `json:"id,omitempty" yaml:"id"`
	Path    string `json:"path,omitempty" yaml:"path"`
	Version string `json:"version,omitempty" yaml:"version"`
	// Config is completely dynamic, because it depends on the extension
	Config map[string]any `json:"config,omitempty" yaml:"config"`
}

// ExternalAppConfig defines an external web app configuration.
type ExternalAppConfig struct {
	URL string `json:"url,omitempty" yaml:"url"`
}

// Web defines the available web configuration.
type Web struct {
	ThemeServer string    `yaml:"theme_server" env:"OC_URL;WEB_UI_THEME_SERVER" desc:"Base URL to load themes from. Will be prepended to the theme path." introductionVersion:"1.0.0"` // used to build Theme in WebConfig
	ThemePath   string    `yaml:"theme_path" env:"WEB_UI_THEME_PATH" desc:"Path to the theme json file. Will be appended to the URL of the theme server." introductionVersion:"1.0.0"` // used to build Theme in WebConfig
	Config      WebConfig `yaml:"config"`
}

// App defines the individual app configuration.
type App struct {
	Disabled *bool          `yaml:"disabled"`
	Config   map[string]any `yaml:"config"`
}

// TokenManager is the config for using the reva token manager
type TokenManager struct {
	JWTSecret string `yaml:"jwt_secret" env:"OC_JWT_SECRET;WEB_JWT_SECRET" desc:"The secret to mint and validate jwt tokens." introductionVersion:"1.0.0"`
}
