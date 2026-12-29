package config

type OpenAPI struct {
	Enabled bool   `yaml:"enabled" env:"OPENAPI_ENABLED" env-default:"true"`
	Addr    string `yaml:"addr" env:"OPENAPI_ADDR" env-default:":9526"`

	// TLS is used by HTTPS OpenAPI server when enabled.
	TLS TLS `yaml:"tls"`

	Observability Observability `yaml:"observability"`
}

type Observability struct {
	MetricsEnabled bool `yaml:"metrics_enabled" env:"OPENAPI_METRICS_ENABLED" env-default:"true"`
	PprofEnabled   bool `yaml:"pprof_enabled" env:"OPENAPI_PPROF_ENABLED" env-default:"false"`
}

func ObservabilityWithDefaults(cfg Observability) Observability {
	return cfg
}
