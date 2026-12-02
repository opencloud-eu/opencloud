package config

import (
	"context"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/shared"
	"go-micro.dev/v4/client"
)

// Config combines all available configuration parts.
type Config struct {
	Commons *shared.Commons `yaml:"-"` // don't use this directly as configuration for a service

	Service Service `yaml:"-"`

	LogLevel string `yaml:"loglevel" env:"OC_LOG_LEVEL;WEBDAV_LOG_LEVEL" desc:"The log level. Valid values are: 'panic', 'fatal', 'error', 'warn', 'info', 'debug', 'trace'." introductionVersion:"1.0.0"`
	Debug    Debug  `yaml:"debug"`

	GRPCClientTLS *shared.GRPCClientTLS `yaml:"grpc_client_tls"`
	GrpcClient    client.Client         `yaml:"-"`

	HTTP HTTP `yaml:"http"`

	OpenCloudPublicURL string `yaml:"opencloud_public_url" env:"OC_URL;OC_PUBLIC_URL" desc:"URL, where OpenCloud is reachable for users." introductionVersion:"1.0.0"`
	WebdavNamespace    string `yaml:"webdav_namespace" env:"WEBDAV_WEBDAV_NAMESPACE" desc:"CS3 path layout to use when forwarding /webdav requests" introductionVersion:"1.0.0"`
	RevaGateway        string `yaml:"reva_gateway" env:"OC_REVA_GATEWAY" desc:"CS3 gateway used to look up user metadata" introductionVersion:"1.0.0"`
	DisablePreviews    bool   `yaml:"disablePreviews" env:"OC_DISABLE_PREVIEWS;WEBDAV_DISABLE_PREVIEWS" desc:"Set this option to 'true' to disable rendering of thumbnails triggered via webdav access. Note that when disabled, all access to preview related webdav paths will return a 404." introductionVersion:"1.0.0"`

	Thumbnails Thumbnails `yaml:"thumbnails"`

	TikaURL                          string   `yaml:"tika_url" env:"OC_TIKA_URL;WEBDAV_TIKA_URL" desc:"URL of an Apache Tika server. When set, thumbnails are generated for documents, raw photos, audio cover art and other formats Tika can extract a preview from. Needs Tika 4.2.0 or newer, started with TIKA_PRESETS=thumbnail. A 4.1.x server works as well, with the preset activated in its config file instead." introductionVersion:"%%NEXT%%"`
	TikaThumbnailMimeTypes           []string `yaml:"tika_thumbnail_mime_types" env:"OC_TIKA_THUMBNAIL_MIME_TYPES;WEBDAV_TIKA_THUMBNAIL_MIME_TYPES" desc:"The mime types sent to Tika for their thumbnail. This replaces the built-in list of the formats a Tika release serves one for. Use it to remove types from that list, or set it empty to send nothing, which leaves a Tika server shared with the search service to the search service alone. To send more types, use OC_TIKA_ADDITIONAL_THUMBNAIL_MIME_TYPES instead. Whatever this setting holds is the whole list, so a '*' alone drops the camera raws: reva types them as images, and only a named entry sends an image to Tika. A named type goes to Tika before anything else. An entry can map a type to the name Tika uses for the format, e.g. image/x-nikon-nef:image/x-raw-nikon. That name decides which parser reads the file, so a raw that Tika only detects as a plain tiff loses its embedded preview. The formats in the built-in list need no mapping." introductionVersion:"%%NEXT%%"`
	AdditionalTikaThumbnailMimeTypes []string `yaml:"additional_tika_thumbnail_mime_types" env:"OC_TIKA_ADDITIONAL_THUMBNAIL_MIME_TYPES;WEBDAV_TIKA_ADDITIONAL_THUMBNAIL_MIME_TYPES" desc:"Additional mime types sent to Tika for their thumbnail. They are added to the built-in list, or to whatever OC_TIKA_THUMBNAIL_MIME_TYPES names instead. This is the usual way to send more types to Tika. A single '*' sends every type that is neither an image nor has a built-in converter, so it never sends an image. An image type that only Tika can read has to be named. An entry can carry a type mapping the same way as in OC_TIKA_THUMBNAIL_MIME_TYPES." introductionVersion:"%%NEXT%%"`

	Context context.Context `yaml:"-"`
}

// Thumbnails is how this service makes previews and where it keeps them. Each
// setting is named the way the thumbnails service names the same one, so
// WEBDAV_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE and the yaml key below it read as
// one name.
type Thumbnails struct {
	GeneratorURL     string `yaml:"generator_url" env:"WEBDAV_THUMBNAILS_GENERATOR_URL" desc:"Base URL of the thumbnail generator service, e.g. http://thumbnails:9186" introductionVersion:"9.0.0"`
	GeneratorTimeout string `yaml:"generator_timeout" env:"WEBDAV_THUMBNAILS_GENERATOR_TIMEOUT" desc:"HTTP timeout for requests to the thumbnail generator, e.g. 30s" introductionVersion:"9.0.0"`
	MaxInputFileSize string `yaml:"max_input_image_file_size" env:"OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE;THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE;WEBDAV_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE" desc:"Maximum file size of an input image a thumbnail is made of. The generator refuses a larger body, so both read the same name by default. Usable common abbreviations: [KB, KiB, MB, MiB, GB, GiB], example: 50MB" introductionVersion:"9.0.0"`

	CacheBackend string `yaml:"cache_backend" env:"WEBDAV_THUMBNAILS_CACHE_BACKEND" desc:"Cache backend for thumbnails: 'none', 'memory', 'nats' or 's3'. 'nats' keeps them in a JetStream object store, by default in the NATS built into OpenCloud, and shares them between all webdav instances. 'file' is read as 'nats'. Default: nats." introductionVersion:"9.0.0"`

	CacheStoreNodes           []string      `yaml:"cache_store_nodes" env:"OC_CACHE_STORE_NODES;WEBDAV_THUMBNAILS_CACHE_STORE_NODES" desc:"A list of NATS nodes the 'nats' thumbnail cache connects to. Defaults to the NATS built into OpenCloud. Set it to use an external NATS. See the Environment Variable Types description for more details." introductionVersion:"%%NEXT%%"`
	CacheStoreDatabase        string        `yaml:"cache_store_database" env:"WEBDAV_THUMBNAILS_CACHE_STORE_DATABASE" desc:"Name of the JetStream object store bucket the 'nats' thumbnail cache uses. It is created when it does not exist." introductionVersion:"%%NEXT%%"`
	CacheTTL                  time.Duration `yaml:"cache_ttl" env:"WEBDAV_THUMBNAILS_CACHE_TTL" desc:"How long the 'nats' thumbnail cache keeps a thumbnail after it was made, as a duration like 720h. A thumbnail asked for after that is made again. 0 keeps thumbnails until the bucket is deleted." introductionVersion:"%%NEXT%%"`
	CacheMaxSize              string        `yaml:"cache_max_size" env:"WEBDAV_THUMBNAILS_CACHE_MAX_SIZE" desc:"Maximum size of the 'nats' thumbnail cache, e.g. 10GB. A full cache keeps what it has and does not take new thumbnails: they are made on every request until WEBDAV_THUMBNAILS_CACHE_TTL frees room. Empty leaves the bound to the NATS server. Usable common abbreviations: [KB, KiB, MB, MiB, GB, GiB]." introductionVersion:"%%NEXT%%"`
	CacheAuthUsername         string        `yaml:"cache_username" env:"OC_CACHE_AUTH_USERNAME;WEBDAV_THUMBNAILS_CACHE_AUTH_USERNAME" desc:"The username to authenticate with the NATS of the 'nats' thumbnail cache." introductionVersion:"%%NEXT%%"`
	CacheAuthPassword         string        `yaml:"cache_password" env:"OC_CACHE_AUTH_PASSWORD;WEBDAV_THUMBNAILS_CACHE_AUTH_PASSWORD" desc:"The password to authenticate with the NATS of the 'nats' thumbnail cache." introductionVersion:"%%NEXT%%"`
	CacheEnableTLS            bool          `yaml:"cache_enable_tls" env:"OC_CACHE_ENABLE_TLS;WEBDAV_THUMBNAILS_CACHE_ENABLE_TLS" desc:"Enable TLS for the connection to the NATS of the 'nats' thumbnail cache." introductionVersion:"%%NEXT%%"`
	CacheTLSInsecure          bool          `yaml:"cache_tls_insecure" env:"OC_INSECURE;OC_CACHE_TLS_INSECURE;WEBDAV_THUMBNAILS_CACHE_TLS_INSECURE" desc:"Whether to skip verifying the TLS certificate of the NATS of the 'nats' thumbnail cache." introductionVersion:"%%NEXT%%"`
	CacheTLSRootCACertificate string        `yaml:"cache_tls_root_ca_certificate" env:"OC_CACHE_TLS_ROOT_CA_CERTIFICATE;WEBDAV_THUMBNAILS_CACHE_TLS_ROOT_CA_CERTIFICATE" desc:"The root CA certificate used to validate the TLS certificate of the NATS of the 'nats' thumbnail cache. If provided, WEBDAV_THUMBNAILS_CACHE_TLS_INSECURE is seen as false." introductionVersion:"%%NEXT%%"`
	Resolutions               []string      `yaml:"resolutions" env:"THUMBNAILS_RESOLUTIONS;WEBDAV_THUMBNAILS_RESOLUTIONS" desc:"Allowed thumbnail edge lengths, like 512. Each axis of a requested size is rounded up to the next one of these before the box is sent to the generator. Legacy WidthxHeight entries are still accepted and contribute both of their sides, each capped at 2048, the largest box the built-in generator accepts by default." introductionVersion:"9.0.0"`
	CacheS3Bucket             string        `yaml:"cache_s3_bucket" env:"WEBDAV_THUMBNAILS_CACHE_S3_BUCKET" desc:"S3 bucket name for thumbnail cache when WEBDAV_THUMBNAILS_CACHE_BACKEND is 's3'." introductionVersion:"9.0.0"`
	CacheS3Region             string        `yaml:"cache_s3_region" env:"WEBDAV_THUMBNAILS_CACHE_S3_REGION" desc:"S3 region for thumbnail cache when WEBDAV_THUMBNAILS_CACHE_BACKEND is 's3'." introductionVersion:"9.0.0"`
	CacheS3Endpoint           string        `yaml:"cache_s3_endpoint" env:"WEBDAV_THUMBNAILS_CACHE_S3_ENDPOINT" desc:"S3 endpoint URL (for MinIO or compatible services) when WEBDAV_THUMBNAILS_CACHE_BACKEND is 's3'." introductionVersion:"9.0.0"`
	CacheS3AccessKey          string        `yaml:"cache_s3_access_key" env:"WEBDAV_THUMBNAILS_CACHE_S3_ACCESS_KEY" desc:"S3 access key for thumbnail cache authentication." introductionVersion:"9.0.0"`
	CacheS3SecretKey          string        `yaml:"cache_s3_secret_key" env:"WEBDAV_THUMBNAILS_CACHE_S3_SECRET_KEY" desc:"S3 secret key for thumbnail cache authentication." introductionVersion:"9.0.0"`
	AdditionalSourceTypes     []string      `yaml:"additional_source_types" env:"OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES;WEBDAV_THUMBNAILS_ADDITIONAL_SOURCE_TYPES" desc:"Additional mime types a preview is announced and attempted for, e.g. image/vnd.microsoft.icon for a generator that reads icons. The built-in list is included; this only adds to them. An announced type that the Tika list does not name and no built-in converter takes goes to the generator as it is, an image always and anything else unless the Tika list has '*'; a type the running generator cannot read answers 404. Announcing a type does not send it to Tika, naming it in the Tika list does." introductionVersion:"9.0.0"`

	AdditionalGeneratorFormats []string `yaml:"additional_generator_formats" env:"OC_THUMBNAILS_ADDITIONAL_GENERATOR_FORMATS;WEBDAV_THUMBNAILS_ADDITIONAL_GENERATOR_FORMATS" desc:"Additional formats the thumbnail generator writes, one per type it writes, as type:format entries, e.g. image/webp:webp. The format is the name the generator's own format filter uses. The built-in list is included; an entry for a type that is already listed replaces it. A type that is not listed is asked for as a JPEG instead, because what the generator behind the URL really writes is its own business." introductionVersion:"9.0.0"`
	AdditionalOutputTypes      []string `yaml:"additional_output_types" env:"OC_THUMBNAILS_ADDITIONAL_OUTPUT_TYPES;WEBDAV_THUMBNAILS_ADDITIONAL_OUTPUT_TYPES" desc:"Additional types a thumbnail is returned in, one per type of the image it is made from, as source:target entries, e.g. image/vnd.microsoft.icon:image/png. The built-in list is included; an entry for a source type that is already listed replaces it. The target is asked for by the name WEBDAV_THUMBNAILS_ADDITIONAL_GENERATOR_FORMATS gives it. A type that is not listed becomes a JPEG; a target this service has no format name for is asked for as a JPEG as well." introductionVersion:"9.0.0"`

	FontMapFile string `yaml:"txt_fontmap_file" env:"THUMBNAILS_TXT_FONTMAP_FILE;WEBDAV_THUMBNAILS_TXT_FONTMAP_FILE" desc:"The path to a font map file for txt thumbnails." introductionVersion:"9.0.0"`
}
