# Put it on Google Cloud (Cloud Run, free)

```
deploy/cloudrun/deploy.sh
```

Run it from the exposure-xray folder on your computer, with `.env` filled in
(`SEC_USER_AGENT` and `XRAY_PASSWORD` are required). It takes about five minutes the first
time. Running it again later updates the app and leaves your data alone.

## How it fits the free tier

- **Address and HTTPS:** Cloud Run's own `https://exposure-xray-….run.app` address, with
  HTTPS built in. No IP address to pay for, no domain, no VM.
- **Your data:** the app's data folder (imports, prices, overrides and the SEC cache) sits in
  a Cloud Storage bucket mounted into the container, so it survives when Cloud Run sleeps.
  It's plain JSON and CSV files, a few MB in all.
- **One instance only:** the service is capped at one instance, so there's only one writer.
- **No scheduler:** nothing needs to run on a timer. Fund holdings refresh when you open the
  page and they're more than a week old. That leaves Cloud Scheduler's free jobs for the
  comic app.
- **Sleeping:** the first visit after a quiet spell takes a few seconds. The first report
  ever takes a minute or two while the SEC data comes in; the request timeout is 15 minutes.

## What could cost money

These are the free allowances listed in the comic app's DEPLOY-GCP.md, which were checked on
Google's pricing pages on Nov 28, 2026. They're per billing account, so this app and the
comic app share them.

| Piece | Free each month | This app's use |
|---|---|---|
| Cloud Run (request-based) | 180,000 vCPU-seconds, 360,000 GiB-seconds, 2 million requests | A few seconds per visit; a minute or two for a fund family's first look-up. |
| Cloud Run outbound traffic | 1 GiB within North America | The report is compressed: about 100 to 200 KB per visit with a total-market fund, far less without. Downloads from the SEC are inbound and free. |
| Cloud Storage | 5 GB, 5,000 Class A and 50,000 Class B operations, in us-west1, us-central1 or us-east1 | A few MB. Each save is a few Class A operations; each visit reads a few dozen small files (Class B). Soft delete is off, so deleted files aren't kept and billed. |
| Artifact Registry | 0.5 GB | About 15 MB per image, and only the 2 newest are kept. Shared with the comic app's images. |
| Cloud Build | 2,500 build-minutes | A minute or two each time you deploy. |

There's no static IP, no load balancer and no Secret Manager secret, so none of their charges
apply. Set a budget alert at $1 under Billing → Budgets & alerts, so you'd hear about any
charge right away.

## Before you start

1. A Google Cloud project with billing turned on (the same one as the comic app is fine).
2. The Google Cloud CLI, signed in:
   ```
   gcloud auth login
   gcloud config set project YOUR_PROJECT_ID
   ```
3. `.env` filled in.

`DRY_RUN=1 deploy/cloudrun/deploy.sh` prints every gcloud command without running it.

## After it's up

- `deploy/cloudrun/deploy.sh backup` copies your imports and overrides to `backups/`.
- `deploy/cloudrun/deploy.sh logs` shows the app's log (fund look-up failures show there too).
- To change themes, sectors or look-alikes on Cloud Run, upload the file to the bucket:
  `gcloud storage cp overrides/themes.json gs://YOUR_PROJECT-exposure-xray/overrides/themes.json`

## One thing not yet known

The SEC limits automated traffic by IP address and User-Agent. I couldn't test whether it
treats requests from Cloud Run's shared Google addresses any differently. If the Funds tab
shows "SEC refused … (403)" on Cloud Run but `exposure-xray check` works at home, import
and run the report at home once (it fills the cache), then upload the `cache` folder to the
bucket with `gcloud storage cp -r data/cache gs://YOUR_PROJECT-exposure-xray/`.
