package main

import (
	"context"
	_ "embed"
	"net/http"
	"os"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/playground"
	"github.com/Gratheon/log-lib-go"
	"github.com/Gratheon/swarm-api/graph"
	"github.com/Gratheon/swarm-api/graph/generated"
	"github.com/Gratheon/swarm-api/redisPubSub"
	"github.com/go-chi/chi/v5"
	// Keep chi v4 middleware for RequestID until log-lib-go is bumped to its chi v5
	// release: log-lib-go reads the request ID with the v4 context key.
	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/cors"
)

//go:embed schema.graphql
var graphqlSchema string

func main() {
	logger.Info("Starting service")

	logger.Info("Reading config")
	readConfig()

	logger.Info("Initializing logger")
	logrusInstance := logger.InitLogging()

	logger.Info("Initializing redis")
	redisPubSub.InitRedis()

	logger.Info("Initializing router")
	router := chi.NewRouter()

	// Add request ID middleware first so all logs include it
	router.Use(middleware.RequestID)
	router.Use(logger.NewTraceMiddleware("swarm-api"))
	router.Use(httpMetricsMiddleware)

	if os.Getenv("TESTING") != "true" {
		err := RegisterGraphQLSchema(graphqlSchema)
		if err != nil {
			logger.Error("Failed to register schema: " + err.Error())
		}
	} else {
		logger.Info("Skipping schema registration in test mode")
	}

	// Add CORS middleware around every request
	// See https://github.com/rs/cors for full option listing
	router.Use(cors.New(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedHeaders:   []string{"*", "token"},
		AllowCredentials: true,
		Debug:            os.Getenv("ENV_ID") == "dev",
	}).Handler)

	router.Use(authMiddleware)
	//router.Use(logToBugsnag)
	router.Use(logger.NewStructuredLogger(logrusInstance))

	router.Handle("/metrics", metricsHandler())
	router.Handle("/", playground.Handler("GraphQL playground", "/graphql"))

	serveStaticFiles(router)

	logger.Info("Connecting to DB")
	rootResolver := &graph.Resolver{}
	rootResolver.ConnectToDB()

	gqlGenConfig := generated.Config{Resolvers: rootResolver}
	gqlGenServer := handler.NewDefaultServer(generated.NewExecutableSchema(gqlGenConfig))
	gqlGenServer.AroundFields(graphqlResolverMetricsMiddleware)
	gqlGenServer.SetErrorPresenter(graphqlErrorPresenter)
	registerDBPoolMetrics(rootResolver.Db.DB)

	dataLoaderMiddleware := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			loaders := &graph.Loaders{
				HivesByApiaryLoader:  graph.NewHiveLoader(rootResolver.Db),
				BoxesByHiveLoader:    graph.NewBoxLoader(rootResolver.Db),
				FamilyByHiveLoader:   graph.NewFamilyLoader(rootResolver.Db),
				FramesByBoxLoader:    graph.NewFrameLoader(rootResolver.Db),
				FrameSideLoader:      graph.NewFrameSideLoader(rootResolver.Db),
				LastInspectionLoader: graph.NewLastInspectionLoader(rootResolver.Db),
			}
			ctx := context.WithValue(r.Context(), graph.LoadersKey, loaders)
			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
		})
	}

	router.Handle("/graphql", dataLoaderMiddleware(graphqlLoggingMiddleware(gqlGenServer)))

	httpHost := "0.0.0.0:8100"

	logger.Info("Server running on http://" + httpHost + "/graphql")

	err := http.ListenAndServe(httpHost, router)

	if err != nil {
		logrusInstance.WithError(err).Error("HTTP server failed")
		panic(err)
	}
}

func serveStaticFiles(router *chi.Mux) {
	root := "./public"
	fs := http.FileServer(http.Dir(root))

	router.Get("/files/*", func(w http.ResponseWriter, r *http.Request) {
		logger.Info(root + r.RequestURI)
		if _, err := os.Stat(root + r.RequestURI); os.IsNotExist(err) {
			http.StripPrefix(r.RequestURI, fs).ServeHTTP(w, r)
		} else {
			fs.ServeHTTP(w, r)
		}
	})
}
