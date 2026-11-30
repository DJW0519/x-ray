#!/usr/bin/env bash
# Puts Exposure X-ray on Google Cloud Run, inside the free tier, with:
#   - HTTPS on Cloud Run's own https://...run.app address (no domain, no fixed IP to pay for)
#   - the app's data folder (your imports, prices, overrides and the SEC cache) in a Cloud
#     Storage bucket mounted into the container, so it survives the instance
#   - no scheduler: fund holdings are refreshed when you open the page and they're a week old
#
# Run it from the exposure-xray folder on your own computer:
#   deploy/cloudrun/deploy.sh          set everything up the first time, or update the app
#   deploy/cloudrun/deploy.sh backup   copy the data folder from the bucket to ./backups
#   deploy/cloudrun/deploy.sh logs     show the app's recent log
#
# Settings (environment variables, all optional except a project):
#   GCP_PROJECT   your project id (default: gcloud's current project)
#   GCP_REGION    us-west1 (Cloud Storage's free tier only covers us-west1, us-central1, us-east1)
#   DRY_RUN=1     print the gcloud commands instead of running them
set -euo pipefail

PROJECT="${GCP_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}"
REGION="${GCP_REGION:-us-west1}"
NAME=exposure-xray
HERE="$(cd "$(dirname "$0")" && pwd)"
APP="$(cd "$HERE/../.." && pwd)"
BUCKET="${XRAY_BUCKET:-$PROJECT-exposure-xray}"
SA="$NAME-run@$PROJECT.iam.gserviceaccount.com"
REPO="$REGION-docker.pkg.dev/$PROJECT/$NAME"

say() { printf '\n== %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
dry() { [[ "${DRY_RUN:-}" == 1 ]]; }
gc() {
	if dry; then { printf '+ gcloud'; printf ' %q' "$@"; echo; } >&2; return 0; fi
	gcloud --project "$PROJECT" --quiet "$@"
}
exists() { ! dry && gc "$@" >/dev/null 2>&1; }

command -v gcloud >/dev/null || die "install the Google Cloud CLI first: https://cloud.google.com/sdk/docs/install"
[[ -n "$PROJECT" ]] || die "set GCP_PROJECT, or run: gcloud config set project YOUR_PROJECT"
case "$REGION" in
us-west1 | us-central1 | us-east1) ;;
*) echo "warning: $REGION is outside Cloud Storage's free regions (us-west1, us-central1, us-east1); the bucket will be billed." >&2 ;;
esac

envval() { sed -n "s/^$1=//p" "$APP/.env" | tail -1 | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"; }

case "${1:-deploy}" in
logs) gc run services logs read "$NAME" --region "$REGION" --limit 100; exit ;;
backup)
	dest="$APP/backups/$(date +%Y%m%d-%H%M)"
	mkdir -p "$dest"
	for part in accounts overrides prices.json; do
		gc storage cp -r "gs://$BUCKET/$part" "$dest/" 2>/dev/null || true
	done
	echo "Saved to backups/$(basename "$dest") (the SEC cache is left out; it's rebuilt on its own)"
	exit
	;;
deploy) ;;
*) die "unknown command $1 (deploy, backup, logs)" ;;
esac

# --- checks before anything is created ---------------------------------------
[[ -f "$APP/.env" ]] || die "make .env first: cp .env.example .env, then fill it in"
PW="$(envval XRAY_PASSWORD)"
[[ -n "$PW" ]] || die ".env has no XRAY_PASSWORD. On a public address that's required, or anyone could see your holdings."
UA="$(envval SEC_USER_AGENT)"
[[ "$UA" == *@* && "$UA" != *you@example.com* ]] || die ".env needs SEC_USER_AGENT with your name and email, like \"Jane Doe jane@example.com\". The SEC turns away requests without one."

say "Turning on Cloud Run, Cloud Build, Artifact Registry and Cloud Storage (no-op if on)"
gc services enable run.googleapis.com cloudbuild.googleapis.com artifactregistry.googleapis.com \
	storage.googleapis.com iam.googleapis.com

say "Bucket gs://$BUCKET for the data folder ($REGION)"
if ! exists storage buckets describe "gs://$BUCKET"; then
	# No soft delete: deleted files would otherwise be kept (and billed) for 7 days.
	gc storage buckets create "gs://$BUCKET" --location "$REGION" --default-storage-class STANDARD \
		--uniform-bucket-level-access --public-access-prevention --soft-delete-duration 0
fi
lifecycle="$(mktemp)"
trap 'rm -f "$lifecycle" "${envfile:-}" "${svc:-}" "${policy:-}"' EXIT
cat >"$lifecycle" <<'JSON'
{"rule": [{"action": {"type": "Delete"}, "condition": {"age": 7, "matchesPrefix": ["build-source/", "build-logs/"]}}]}
JSON
gc storage buckets update "gs://$BUCKET" --lifecycle-file "$lifecycle"

say "Service account that can use only that bucket"
if ! exists iam service-accounts describe "$SA"; then
	gc iam service-accounts create "$NAME-run" --display-name "Exposure X-ray (Cloud Run)"
	dry || sleep 10 # a new account takes a moment to be usable
fi
gc storage buckets add-iam-policy-binding "gs://$BUCKET" --member "serviceAccount:$SA" --role roles/storage.objectUser >/dev/null

say "Image repository (keeps the 2 newest images, well under the 0.5 GB free)"
if ! exists artifacts repositories describe "$NAME" --location "$REGION"; then
	gc artifacts repositories create "$NAME" --repository-format docker --location "$REGION"
fi
policy="$(mktemp)"
cat >"$policy" <<'JSON'
[
  {"name": "keep-newest", "action": {"type": "Keep"}, "mostRecentVersions": {"keepCount": 2}},
  {"name": "delete-rest", "action": {"type": "Delete"}, "condition": {"tagState": "any"}}
]
JSON
gc artifacts repositories set-cleanup-policies "$NAME" --location "$REGION" --policy "$policy" --no-dry-run >/dev/null

say "Building the app with Cloud Build"
IMAGE="$REPO/app:$(date +%Y%m%d-%H%M%S)"
gc builds submit "$APP" --tag "$IMAGE" \
	--gcs-source-staging-dir "gs://$BUCKET/build-source" --gcs-log-dir "gs://$BUCKET/build-logs"

say "Deploying to Cloud Run"
# Settings go in as environment variables on the service (visible only to people with
# access to your project). Plain JSON strings are valid YAML, which keeps any character safe.
jstr() { local s=${1//\\/\\\\}; s=${s//\"/\\\"}; printf '"%s"' "$s"; }
envfile="$(mktemp)"
{
	while IFS= read -r line || [[ -n "$line" ]]; do
		[[ "$line" =~ ^([A-Z_][A-Z0-9_]*)=(.*)$ ]] || continue
		key="${BASH_REMATCH[1]}" val="${BASH_REMATCH[2]}"
		val="${val%\"}" val="${val#\"}" val="${val%\'}" val="${val#\'}"
		[[ -n "$val" ]] || continue
		case "$key" in XRAY_ADDR | XRAY_DATA_DIR | PORT) continue ;; esac
		printf '        - name: %s\n          value: %s\n' "$key" "$(jstr "$val")"
	done <"$APP/.env"
} >"$envfile"
svc="$(mktemp)"
cat >"$svc" <<YAML
apiVersion: serving.knative.dev/v1
kind: Service
metadata:
  name: $NAME
spec:
  template:
    metadata:
      annotations:
        autoscaling.knative.dev/minScale: '0'
        # One instance only: the data folder has a single copy, so there must be one writer.
        autoscaling.knative.dev/maxScale: '1'
        run.googleapis.com/execution-environment: gen2
        run.googleapis.com/cpu-throttling: 'true'
    spec:
      serviceAccountName: $SA
      containerConcurrency: 20
      # The first look-up of a fund family at the SEC can take a few minutes.
      timeoutSeconds: 900
      containers:
      - image: $IMAGE
        resources:
          limits:
            cpu: '1'
            memory: 512Mi
        env:
        - name: XRAY_DATA_DIR
          value: /mnt/xray
$(cat "$envfile")
        volumeMounts:
        - name: data
          mountPath: /mnt/xray
      volumes:
      - name: data
        csi:
          driver: gcsfuse.run.googleapis.com
          readOnly: false
          volumeAttributes:
            bucketName: $BUCKET
YAML
if dry && [[ -n "${KEEP_YAML:-}" ]]; then cp "$svc" "$KEEP_YAML"; fi
gc run services replace "$svc" --region "$REGION" >/dev/null
# The page is public so your phone can reach it; the app's own password protects it.
gc run services add-iam-policy-binding "$NAME" --region "$REGION" --member allUsers --role roles/run.invoker >/dev/null
URL="$(gc run services describe "$NAME" --region "$REGION" --format='value(status.url)')"
dry && URL="https://$NAME-abc123-uw.a.run.app"

say "Done"
echo "Open $URL and sign in with any user name and your XRAY_PASSWORD."
echo "The first visit after a quiet spell takes a few seconds while the app wakes up,"
echo "and the very first report takes a minute or two while fund holdings come from the SEC."
