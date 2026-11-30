# First run

## 1. Try it with sample data (no network, 1 minute)

Needs Go 1.25 or newer, or use Docker (step 4).

```
make sample
```

Open http://localhost:8096. You'll see two made-up accounts (E*Trade and SoFi) holding VOO,
QQQ, SMH, VTI and a few stocks, NVIDIA's total across all of them, and a few positions at a
loss with wash-sale notes. Nothing leaves your machine. Stop it with Ctrl-C. Sample data
lives in `data-sample/`, away from your real data.

## 2. Settings

```
cp .env.example .env
```

Fill in `SEC_USER_AGENT` with your name and email (the SEC requires it) and set an
`XRAY_PASSWORD` if other people can reach your computer. Then check the SEC connection:

```
set -a; . ./.env; set +a
./exposure-xray check
```

It should list thousands of companies and fund share classes. An error there names what to fix.

## 3. Your real accounts

```
make docker-run
```

(Or `make run` if you installed Go instead of Docker.)

Open http://localhost:8096, go to **Import**:

- **E*Trade positions:** on the E*Trade site, open **Accounts**, then **Portfolio**, and pick
  the account. Press the **download** icon above the positions table and choose CSV (or
  spreadsheet). Each account downloads as its own file, so import each one under its own
  account name.
- **E*Trade transactions** (for the wash-sale check): open **Accounts**, then **Transactions**
  (some guides call it Transaction History). Pick a custom date range covering the last 60
  days, press the **download** icon and choose the spreadsheet format. Import it into the same
  account as that account's positions.
- These menu names come from third-party guides, since E*Trade publishes none, so they may
  read a little differently on the site. After each import the app shows which column each
  number came from, so you can see it read the file right.
- **SoFi:** if you can't find a download, use the paste box: one line per holding with the
  symbol, shares, market value and cost basis, like `NVDA 25 3750 4100`, and `CASH 600` for
  cash. The blank template works the same way.

The first report takes a minute or two while the fund holdings come from the SEC. After that
it's quick, and the funds refresh by themselves once a week.

Values follow the market by themselves: each holding is priced at its latest close when you
open the page (mutual funds included), and **Update prices** fetches them right away. To fix
a share count or cost basis, or add something you didn't import, use **Edit** and the add row
on the **Positions** tab. A new import of that account replaces those changes.

To see only what you could sell, tick **Retirement** on your retirement accounts and press
**Hide retirement accounts** at the top. **Hide** on any holding or account does the same for
just that one, and it stays hidden after a new import.

Check the **Funds** tab: each fund's date, and what share of it was tied to a known company.
If a fund's numbers matter and its SEC date is old, download the issuer's daily holdings CSV
from the fund's page and add it under "Give a fund its own holdings file".

## 4. Docker instead of Go

```
docker build -t exposure-xray .
docker run --rm -p 8096:8096 --env-file .env -v "$PWD/data:/app/data" exposure-xray
```
