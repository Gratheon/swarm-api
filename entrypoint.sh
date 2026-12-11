#!/bin/sh
set -e

DSN="${DB_DSN_MIGRATE:-}"

if [ -z "$DSN" ]; then
  CONFIG_FILE="config/config.${ENV_ID:-prod}.json"
  echo "Using config file: $CONFIG_FILE"

  if [ ! -f "$CONFIG_FILE" ]; then
    echo "Error: neither DB_DSN_MIGRATE env var nor $CONFIG_FILE is set"
    exit 1
  fi

  DSN=$(jq -r '.db_dsn_migrate' "$CONFIG_FILE")
fi

if [ -z "$DSN" ] || [ "$DSN" = "null" ]; then
  echo "Error: could not resolve db_dsn_migrate"
  exit 1
fi

echo "Running database migrations..."
# Run migrations using the goose binary copied from the build stage
/app/goose -dir migrations postgres "$DSN" up
echo "Migrations complete."

echo "Starting swarm-api..."
# Execute the main application binary
exec /app/swarm-api
