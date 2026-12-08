package config

import (
	"context"
	"crypto"
	"os"

	"github.com/antonybholmes/go-sys"
	"github.com/antonybholmes/go-sys/log"
	awsauth "github.com/antonybholmes/go-web/auth/aws"
	"github.com/antonybholmes/go-web/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"go.yaml.in/yaml/v4"
)

type AppConfig struct {
	Auth struct {
		Keys struct {
			JwtES256PublicKey crypto.PublicKey `yaml:"-"`
		} `yaml:"-"`
	} `yaml:"-"`
	AWS struct {
		S3 struct {
			Bucket aws.S3Bucket `yaml:"-"`
		} `yaml:"-"`
		SQS struct {
			URLs struct {
				Mail string `yaml:"mail"`
				Dev  struct {
					Jobs struct {
						Submit  string `yaml:"submit"`
						Workers struct {
							Test   string `yaml:"test"`
							Crispr string `yaml:"crispr"`
						} `yaml:"workers"`
					} `yaml:"jobs"`
				} `yaml:"dev"`
				Prod struct {
					Jobs struct {
						Submit  string `yaml:"submit"`
						Workers struct {
							Test   string `yaml:"test"`
							Crispr string `yaml:"crispr"`
						} `yaml:"workers"`
					} `yaml:"jobs"`
				} `yaml:"prod"`
			} `yaml:"urls"`
			Threads         int `yaml:"threads"`
			WaitTimeSecs    int `yaml:"waitTimeSecs"`
			MaxReceiveCount int `yaml:"maxReceiveCount"`
		} `yaml:"sqs"`
	} `yaml:"aws"`
	Scripts struct {
		Python struct {
			Virtualenvs struct {
				Test struct {
					Path string `yaml:"path"`
				} `yaml:"test"`
				Crispr struct {
					Path string `yaml:"path"`
				} `yaml:"crispr"`
			} `yaml:"virtualenvs"`
		} `yaml:"python"`
	} `yaml:"scripts"`
	Files struct {
		TmpDir string `yaml:"tmp"`
	} `yaml:"files"`

	App struct {
		URL         string `yaml:"url"`
		Domain      string `yaml:"domain"`
		LogFile     string `yaml:"logFile"`
		Port        string `yaml:"port"`
		DatabaseURL string `yaml:"-"`
		Email       struct {
			From string `yaml:"from"`
		} `yaml:"email"`
		Version         sys.VersionInfo `yaml:"-"`
		TrustedProxies  []string        `yaml:"trustedProxies"`
		MaxBodyBytes    int64           `yaml:"maxBodyBytes"`
		PollIntervalSec int             `yaml:"pollIntervalSeconds"`
	} `yaml:"app"`
	Cors struct {
		AllowOrigins     []string `yaml:"allowOrigins"`
		AllowMethods     []string `yaml:"allowMethods"`
		AllowHeaders     []string `yaml:"allowHeaders"`
		AllowCredentials bool     `yaml:"allowCredentials"`
		MaxAge           int      `yaml:"maxAge"`
	} `yaml:"cors"`
	Outbox struct {
		Duration int `yaml:"duration"`
	} `yaml:"outbox"`
}

const (
	Name       = "Experiments Jobs Service"
	AppName    = "edb-jobs-service"
	Copyright  = "Copyright (C) 2026 Antony Holmes"
	ConfigFile = "config.yaml"
)

func Load(ctx context.Context, ssmClient *ssm.Client) *AppConfig {
	data, err := os.ReadFile(ConfigFile)

	if err != nil {
		log.Fatal().Msgf("failed to parse config file: %v", err)
		os.Exit(1)
	}

	var cfg AppConfig

	if err := yaml.Load(data, &cfg); err != nil {
		log.Fatal().Msgf("failed to parse config file: %v", err)
		os.Exit(1)
	}

	cfg.App.Version = sys.Must(sys.LoadVersionInfo("version.json"))

	//cfg.App.DatabaseURL = env.EnvOrMust("DATABASE_URL", cfg.App.DatabaseURL)

	ssmDbStore := aws.NewSSMStore(ssmClient, "/edb-db-server")

	ssmDbSettingsStore := aws.NewSSMSettingsStore(ssmDbStore)

	cfg.App.DatabaseURL, err = ssmDbSettingsStore.GetAutoSecureSetting(ctx, "/databases/edb/url") //ssmDbSettingsStore.GetAutoSecureSetting(ctx, "/databases/jobs/url")
	//os.Getenv("JOBS_DATABASE_URL")
	if err != nil {
		log.Fatal().Msgf("failed to get jobs database URL from SSM: %v", err)
	}

	ssmJobsStore := aws.NewSSMStore(ssmClient, "/edb-jobs-service")
	ssmSettingsStore := aws.NewSSMSettingsStore(ssmJobsStore)

	err = ssmSettingsStore.GetJsonSetting(ctx, "/s3/jobs/bucket", aws.ParameterModeNone, &cfg.AWS.S3.Bucket)
	if err != nil {
		log.Fatal().Msgf("failed to get S3 bucket from SSM: %v", err)
		os.Exit(1)
	}

	//
	// Load EC keys
	//
	ssmEdbStore := aws.NewSSMStore(ssmClient, "/edb-server")
	ssmKeyStore := awsauth.NewSSMKeyStore(ssmEdbStore)

	key, err := ssmKeyStore.CurrrentKey(ctx)
	if err != nil {
		log.Fatal().Msgf("load keys: %v", err)
	}

	cfg.Auth.Keys.JwtES256PublicKey = key.PublicKey
	if err != nil {
		log.Fatal().Msgf("%s", err)
	}

	return &cfg
}

// func Instance() *AppConfig {
// 	once.Do(func() {
// 		cfg = LoadConfig()
// 	})

// 	return cfg
// }
