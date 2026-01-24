package cache

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	ghtransport "github.com/bored-engineer/github-conditional-http-transport"
	bboltstorage "github.com/bored-engineer/github-conditional-http-transport/bbolt"
	"github.com/bored-engineer/github-conditional-http-transport/memory"
	pebblestorage "github.com/bored-engineer/github-conditional-http-transport/pebble"
	redisstorage "github.com/bored-engineer/github-conditional-http-transport/redis"
	s3storage "github.com/bored-engineer/github-conditional-http-transport/s3"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog/log"
)

// Config holds storage back-end settings.
type Config struct {
	PebbleDBPath  string
	BoltDBPath    string
	BoltDBBucket  string
	S3Bucket      string
	S3Region      string
	S3Endpoint    string
	S3Prefix      string
	RedisAddr     string
	RedisPort     string
	RedisUsername string
	RedisPassword string
	RedisDB       int
}

// SetUpStorage selects and initializes a storage backend, returning a closer if needed.
func SetUpStorage(ctx context.Context, cfg Config) (ghtransport.Storage, func()) {
	switch {
	case cfg.PebbleDBPath != "":
		return setupPebble(cfg)
	case cfg.BoltDBPath != "":
		return setupBolt(cfg)
	case cfg.S3Bucket != "":
		return setupS3(ctx, cfg)
	case cfg.RedisAddr != "":
		return setupRedis(cfg)
	default:
		return setupMemory()
	}
}

func setupPebble(cfg Config) (ghtransport.Storage, func()) {
	pebbleStorage, err := pebblestorage.Open(cfg.PebbleDBPath, nil)
	if err != nil {
		log.Fatal().Err(err).Msg("pebblestorage.Open failed")
	}
	closeFn := func() {
		if err := pebbleStorage.DB.Close(); err != nil {
			log.Fatal().Err(err).Msg("(*pebble.DB).Close failed")
		}
	}
	log.Debug().Str("pebble_db", cfg.PebbleDBPath).Msg("using Pebble storage")
	return pebbleStorage, closeFn
}

func setupBolt(cfg Config) (ghtransport.Storage, func()) {
	boltStorage, err := bboltstorage.Open(cfg.BoltDBPath, 0600, nil, []byte(cfg.BoltDBBucket))
	if err != nil {
		log.Fatal().Err(err).Msg("bboltstorage.Open failed")
	}
	closeFn := func() {
		if err := boltStorage.DB.Close(); err != nil {
			log.Fatal().Err(err).Msg("(*bbolt.DB).Close failed")
		}
	}
	log.Debug().Str("bbolt_db", cfg.BoltDBPath).Str("bucket", cfg.BoltDBBucket).Msg("using bbolt storage")
	return boltStorage, closeFn
}

func setupS3(ctx context.Context, cfg Config) (ghtransport.Storage, func()) {
	s3Cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(cfg.S3Region))
	if err != nil {
		log.Fatal().Err(err).Msg("config.LoadDefaultConfig failed")
	}
	if cfg.S3Region != "" {
		s3Cfg.Region = cfg.S3Region
	}
	s3Client := s3.NewFromConfig(s3Cfg, func(o *s3.Options) {
		if cfg.S3Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.S3Endpoint)
			// https://xuanwo.io/links/2025/02/aws_s3_sdk_breaks_its_compatible_services/
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
	s3Storage, err := s3storage.New(s3Client, cfg.S3Bucket, cfg.S3Prefix)
	if err != nil {
		log.Fatal().Err(err).Msg("s3storage.New failed")
	}
	log.Debug().Str("s3_bucket", cfg.S3Bucket).Str("s3_prefix", cfg.S3Prefix).Msg("using S3 storage")
	return s3Storage, nil
}

func setupRedis(cfg Config) (ghtransport.Storage, func()) {
	redisURL := fmt.Sprintf("%s:%s", cfg.RedisAddr, cfg.RedisPort)
	redisClient := redis.NewClient(&redis.Options{
		Addr:     redisURL,
		Username: cfg.RedisUsername,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	closeFn := func() {
		if err := redisClient.Close(); err != nil {
			log.Error().Err(err).Msg("redis client close failed")
		}
	}
	log.Debug().Str("redis_addr", cfg.RedisAddr).Msg("using Redis storage")
	return redisstorage.New(redisClient), closeFn
}

func setupMemory() (ghtransport.Storage, func()) {
	log.Debug().Msg("using in-memory storage")
	return memory.NewStorage(), nil
}
