#!/bin/bash
# Builds the current commit and puts it live on Cloud Run.
# Only the image changes: the service keeps the environment variables and secrets
# it already has, so no keys belong in this file.
set -euo pipefail
cd "$(dirname "$0")"

PROJECT=carpooly-login
REGION=us-west1
SERVICE=car-backend-latest

if [ -n "$(git status --porcelain)" ]; then
  echo "There are uncommitted changes. Deploy from a clean checkout." >&2
  exit 1
fi

IMAGE="gcr.io/$PROJECT/$SERVICE:$(git rev-parse --short HEAD)"
PREVIOUS=$(gcloud run services describe "$SERVICE" --project "$PROJECT" --region "$REGION" --format='value(status.latestReadyRevisionName)')

docker buildx build --platform=linux/amd64 --push -t "$IMAGE" .
gcloud run services update "$SERVICE" --image "$IMAGE" --project "$PROJECT" --region "$REGION"

URL=$(gcloud run services describe "$SERVICE" --project "$PROJECT" --region "$REGION" --format='value(status.url)')
curl -fsS "$URL/health"
echo "Deployed $IMAGE"
echo "To undo: gcloud run services update-traffic $SERVICE --to-revisions $PREVIOUS=100 --project $PROJECT --region $REGION"
