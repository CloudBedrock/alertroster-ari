// Package config loads alertroster-ari configuration from a YAML file, with
// environment-variable overrides for secrets so credentials need not live on
// disk in production.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Member is one entry in the escalation roster.
type Member struct {
	Name     string `yaml:"name"`
	Endpoint string `yaml:"endpoint"` // Asterisk endpoint, e.g. "PJSIP/ata1"
}

// Config is the full application configuration.
type Config struct {
	ARI struct {
		URL          string `yaml:"url"`           // http://127.0.0.1:8088/ari
		WebsocketURL string `yaml:"websocket_url"` // ws://127.0.0.1:8088/ari/events
		Application  string `yaml:"application"`   // Stasis app name
		Username     string `yaml:"username"`
		Password     string `yaml:"password"`
	} `yaml:"ari"`

	HTTP struct {
		Listen string `yaml:"listen"` // address for the trigger API, e.g. 127.0.0.1:844
	} `yaml:"http"`

	Alert struct {
		Sound       string        `yaml:"sound"`        // Asterisk sound name, e.g. "custom/alert"
		AckDigit    string        `yaml:"ack_digit"`    // DTMF digit that acknowledges, e.g. "1"
		Repeats     int           `yaml:"repeats"`      // times to replay the prompt while waiting for ack
		RingTimeout time.Duration `yaml:"ring_timeout"` // how long to wait for a member to answer
		AckTimeout  time.Duration `yaml:"ack_timeout"`  // how long to wait for the ack digit after answer
		Broadcast   string        `yaml:"broadcast"`    // optional paging endpoint to blast in parallel, e.g. "PJSIP/paging1"
	} `yaml:"alert"`

	// Roster is the default escalation order, used when a trigger omits its own.
	Roster []Member `yaml:"roster"`
}

// Load reads the YAML file at path and applies environment overrides.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	// Secret overrides: keep passwords out of the committed config in production.
	if v := os.Getenv("ALERTROSTER_ARI_PASSWORD"); v != "" {
		c.ARI.Password = v
	}
	if v := os.Getenv("ALERTROSTER_ARI_USERNAME"); v != "" {
		c.ARI.Username = v
	}

	c.applyDefaults()
	return &c, c.validate()
}

func (c *Config) applyDefaults() {
	if c.ARI.URL == "" {
		c.ARI.URL = "http://127.0.0.1:8088/ari"
	}
	if c.ARI.WebsocketURL == "" {
		c.ARI.WebsocketURL = "ws://127.0.0.1:8088/ari/events"
	}
	if c.ARI.Application == "" {
		c.ARI.Application = "alertroster"
	}
	if c.HTTP.Listen == "" {
		c.HTTP.Listen = "127.0.0.1:8440"
	}
	if c.Alert.Sound == "" {
		c.Alert.Sound = "custom/alert"
	}
	if c.Alert.AckDigit == "" {
		c.Alert.AckDigit = "1"
	}
	if c.Alert.Repeats == 0 {
		c.Alert.Repeats = 3
	}
	if c.Alert.RingTimeout == 0 {
		c.Alert.RingTimeout = 30 * time.Second
	}
	if c.Alert.AckTimeout == 0 {
		c.Alert.AckTimeout = 20 * time.Second
	}
}

func (c *Config) validate() error {
	if c.ARI.Password == "" {
		return fmt.Errorf("ari.password is required (set it in config or ALERTROSTER_ARI_PASSWORD)")
	}
	if c.ARI.Username == "" {
		return fmt.Errorf("ari.username is required")
	}
	return nil
}
