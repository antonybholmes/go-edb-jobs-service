package main

import (
	"context"
	"net/http"
	"runtime"
	"time"

	"github.com/antonybholmes/go-edb-jobs-service/config"
	"github.com/antonybholmes/go-jobs"
	dbjobs "github.com/antonybholmes/go-jobs/db"
	"github.com/antonybholmes/go-jobs/handlers"
	jobhandlers "github.com/antonybholmes/go-jobs/handlers"
	awsmail "github.com/antonybholmes/go-mail/aws"
	userdb "github.com/antonybholmes/go-users/db"
	awsdb "github.com/antonybholmes/go-users/db/aws"
	"github.com/antonybholmes/go-users/middleware"
	"github.com/antonybholmes/go-users/token"
	"github.com/antonybholmes/go-web"
	webmiddleware "github.com/antonybholmes/go-web/middleware"
	"github.com/gin-gonic/gin"

	"sync"

	awsjobs "github.com/antonybholmes/go-jobs/aws"
	"github.com/antonybholmes/go-sys/env"
	"github.com/antonybholmes/go-sys/log"
	userfiles "github.com/antonybholmes/go-users/files"
	awsweb "github.com/antonybholmes/go-web/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	// Importing this package sets GOMEMLIMIT automatically from the cgroup memory limit.
	// By default, it sets GOMEMLIMIT to 90% of the cgroup memory limit.
	// Set the AUTOMEMLIMIT environment variable to a ratio in (0.0, 1.0], or "off".
	_ "github.com/KimMachineGun/automemlimit"
)

func main() {
	env.Load()

	ctx := context.Background()

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal().Msgf("load AWS configuration: %v", err)
	}

	ssmClient := ssm.NewFromConfig(awsCfg)

	appconfig := config.Load(ctx, ssmClient)

	log.SetAppName(config.AppName)

	sqsClient := sqs.NewFromConfig(awsCfg)

	pgxConfig, err := pgxpool.ParseConfig(appconfig.App.DatabaseURL)
	if err != nil {
		log.Fatal().Msgf("configure PostgreSQL: %v", err)
	}

	// enable caching for prepared statements
	pgxConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	pgxConfig.ConnConfig.StatementCacheCapacity = 128

	pool, err := pgxpool.NewWithConfig(ctx, pgxConfig)
	if err != nil {
		log.Fatal().Msgf("configure PostgreSQL: %v", err)
	}

	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatal().Msgf("connect to PostgreSQL: %v", err)
	}

	// Create the email queue sending emails in addition to handling job submissions
	emailQueue := awsmail.NewSQSMailQueue(sqsClient,
		appconfig.App.Email.From,
		appconfig.AWS.SQS.URLs.Mail)

	s3Client := s3.NewFromConfig(awsCfg)

	// Create the S3 store for job file uploads.
	s3Store := awsweb.NewS3Store(s3Client, &appconfig.AWS.S3.Bucket)

	// For storing job specific data

	s3ObjectStore := userfiles.NewUserFileS3ObjectStore(s3Store, "jobs")

	s3JobStore := awsjobs.NewS3JobStore(s3ObjectStore)

	// For notifying the job processing queue of new submissions.
	submitJobQueue := awsjobs.NewSQSJobQueue(sqsClient,
		env.ProdOrDev(appconfig.AWS.SQS.URLs.Prod.Jobs.Submit, appconfig.AWS.SQS.URLs.Dev.Jobs.Submit))

	workerQueues := map[jobs.JobType]*awsjobs.SQSJobQueue{
		jobs.JobTypeTest: awsjobs.NewSQSJobQueue(sqsClient,
			env.ProdOrDev(appconfig.AWS.SQS.URLs.Prod.Jobs.Workers.Test,
				appconfig.AWS.SQS.URLs.Dev.Jobs.Workers.Test)),
		jobs.JobTypeCrispr: awsjobs.NewSQSJobQueue(sqsClient,
			env.ProdOrDev(appconfig.AWS.SQS.URLs.Prod.Jobs.Workers.Crispr,
				appconfig.AWS.SQS.URLs.Dev.Jobs.Workers.Crispr)),
	}

	userFileDBStore := userdb.NewUserFileDBStore(pool)
	userS3DBStore := awsdb.NewUserS3DBStore(userFileDBStore, &appconfig.AWS.S3.Bucket)
	dbStore := dbjobs.NewPostgresStore(userS3DBStore)

	runDbStore := dbjobs.NewPostgresRunStore(dbStore, workerQueues)

	// cloudFrontStore := awsweb.NewCloudFrontStore(
	// 	appconfig.Jobs.Domain,
	// 	appconfig.AWS.CloudFront.Jobs.KeyPairID,
	// 	appconfig.AWS.CloudFront.Jobs.PrivateRSAKey,
	// )

	// Define all the consumers we need for each queue

	// handlers := map[jobs.JobType]local.JobFunc{
	// 	jobs.JobTypeCrispr: crispr.ProcessFile,
	// 	jobs.JobTypeTest:   test.ProcessFile,
	// }

	var wg sync.WaitGroup

	// Monitor submitted and completed job queues
	// wg.Go(func() {
	// 	submitJobConsumer := handlers.NewSubmittedJobConsumer(appconfig, sqsClient, emailQueue, pool)
	// 	submitJobConsumer.ConsumeJobs(ctx)
	// })

	// Monitor  job status queue
	wg.Go(func() {
		sqsStore := awsweb.NewSQSStore(sqsClient,
			env.ProdOrDev(appconfig.AWS.SQS.URLs.Prod.Jobs.Submit, appconfig.AWS.SQS.URLs.Dev.Jobs.Submit))

		submitSQSConsumer, err := awsweb.NewSQSConsumer(sqsStore,
			appconfig.AWS.SQS.Threads,
			appconfig.AWS.SQS.WaitTimeSecs,
			appconfig.AWS.SQS.MaxReceiveCount,
		)

		if err != nil {
			log.Fatal().Err(err).Msg("Failed to create SQS consumer")
		}

		submitJobConsumer := handlers.NewSubmitJobConsumer(submitSQSConsumer,
			sqsClient,
			s3Store,
			s3JobStore,
			dbStore,
			submitJobQueue,
			emailQueue)
		submitJobConsumer.ConsumeJobs(ctx)
	})

	// outbox relay for processing completed jobs
	wg.Go(func() {
		relay := NewRelay(runDbStore, time.Duration(appconfig.Outbox.Duration)*time.Second)
		relay.Start(ctx)
	})

	// Monitor run job queue to run jobs
	// wg.Go(func() {
	// 	runJobConsumer := NewRunJobConsumer(appconfig,
	// 		sqsClient,
	// 		s3Store,
	// 		s3JobStore,
	// 		cloudFrontStore,
	// 		runDbStore,
	// 		emailQueue,
	// 		handlers)
	// 	runJobConsumer.ConsumeJobs(ctx)
	// })

	runGin(s3JobStore, submitJobQueue, appconfig)

	wg.Wait()
}

// runGin starts the HTTP server for email requests.
func runGin(
	s3JobStore *awsjobs.S3JobStore,
	jobSender *awsjobs.SQSJobQueue,
	appconfig *config.AppConfig) {
	// once threads are working make a simple server to accept email requests
	// through an HTTP endpoint.

	router := gin.New()
	router.SetTrustedProxies(appconfig.App.TrustedProxies)

	router.Use(gin.Recovery())

	//router.Use(cors.New(corsConfig))                       // Check CORS first
	router.Use(webmiddleware.ErrorHandlerMiddleware()) // Handle errors early
	router.Use(webmiddleware.LoggingMiddleware())      // Log relevant requests only
	//outer.Use(otelgin.Middleware("edb-server"))           // Trace valid requests
	//router.Use(sessions.Sessions(cfg.Session.Name, store)) // Load sessions for routes that need them

	claimsParser := middleware.NewUserJWTParser(webmiddleware.NewJwtClaimsECDSAParser(appconfig.Auth.Keys.JwtES256PublicKey))

	jwtIsAccessTokenMiddleware := middleware.JWTIsSpecificTokenTypeMiddleware(token.TokenTypeAccess, claimsParser)

	v1Routes := router.Group("/v1")

	v1Routes.GET("/about",
		func(c *gin.Context) {
			c.JSON(http.StatusOK, web.AboutResp{
				Name:      config.AppName,
				Version:   appconfig.App.Version.Version,
				Build:     appconfig.App.Version.Build,
				Updated:   appconfig.App.Version.Updated,
				Copyright: config.Copyright,
			})
		})

	v1Routes.GET("/info",
		func(c *gin.Context) {
			web.MakeDataResp(c, "", web.InfoResp{
				Arch:   runtime.GOARCH,
				IpAddr: c.ClientIP(),
			})
		})

	jobRoutes := v1Routes.Group("/jobs", jwtIsAccessTokenMiddleware)

	testJobRoute := jobRoutes.Group("/test")

	// Handle job submissions for test jobs
	jobHandler := jobhandlers.NewSubmitJobHandler("test",
		jobSender,
		s3JobStore,
		&appconfig.AWS.S3.Bucket,
		int64(appconfig.App.MaxBodyBytes),
	)

	testJobRoute.POST("/submit", jobHandler.SubmitJobHandler)

	router.Run(appconfig.App.Port)
}
