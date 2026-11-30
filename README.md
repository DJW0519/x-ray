# Exposure X-ray

What you really own, across your brokerage accounts and inside every fund.

Import the holdings files from SoFi and E*Trade, and the app opens up each ETF and mutual
fund into the stocks it holds, then adds those pieces to what you hold directly. The question
it was built for: **how much of my money is really in NVIDIA**, counting the shares I own plus
NVIDIA's slice of VOO, QQQ, VTI and the rest.

- **Stocks:** every company you own, directly or through funds, biggest first. Tap one to see
  where it comes from: held directly in which account, and how much through each fund (with
  the fund's weight and the date that weight is from).
- **Focus card:** type a ticker (NVDA by default) and see its total, its share of everything,
  and the direct/through-funds split as a bar.
- **Sectors** and **kinds of holding** (stocks, cash, bonds, futures, funds not looked through).
- **Themes:** AI, Semiconductors and Magnificent 7 to start, all editable.
- **Funds:** for each fund, where its holdings came from, how old they are, and its top 10.
- **Positions:** each account's holdings, gains and losses, and anything that couldn't be counted.
  Change shares or cost basis, add a holding or take one out right there, without a new import.
- **Hide and show:** leave a holding or a whole account out of every total, for example your
  retirement accounts when you want to see only what you can sell, and bring it back in a click.
- **Prices that keep up:** values are shares times the latest closing price, fetched for free
  for stocks, ETFs and mutual funds.
- **Losses and wash sales:** positions below cost are flagged, and the app warns when a buy in
  the last 30 days, in any imported account, would make selling at a loss a wash sale.
- **Export:** the whole stock list as CSV.

Nothing signs in to a broker, and nothing trades. You download the files; the app only reads them.

## Run it on your own computer

No hosting needed. Everything you import stays on your machine.

1. Install [Docker Desktop](https://www.docker.com/products/docker-desktop/) and start it.
2. Get the code and make your settings file:
   ```
   git clone https://github.com/DJW0519/x-ray.git
   cd x-ray
   cp .env.example .env
   ```
3. Open `.env` and set `SEC_USER_AGENT` to your name and email, like `"Jane Doe jane@example.com"`.
   The SEC turns away requests without one. `XRAY_PASSWORD` is optional when it only runs on
   your own computer.
4. Start it and open http://localhost:8096:
   ```
   make docker-run
   ```
   Imported files are kept in the `data` folder next to the code, so they survive restarts.
   Stop it with Ctrl-C.

Rather skip Docker? Install [Go](https://go.dev/dl/) 1.25 or newer and run `make run` instead.
It uses the same `.env` and `data` folder.

Want to look around first? `make sample` runs it with made-up accounts and no network.
Then see FIRST-RUN.md for how to download your E*Trade and SoFi files and import them.
Stop the app with Ctrl-C; your data stays in the `data/` folder for next time.

## Prices

Each holding with a share count is valued at shares times its latest closing price. Prices
come from **Yahoo Finance's free chart data**: no key, no sign-up, and it covers stocks, ETFs
and mutual funds (for a mutual fund, the price is its daily NAV, published after the close).

- They're fetched when you open the page and the saved ones are more than 12 hours old, so an
  evening visit picks up that day's close. **Update prices** fetches them now.
- If a fetch fails, the holding keeps its last good price, or the value from your import,
  and the page says which and from what day. Each holding's price and its day are on the
  Positions tab. A failed symbol is tried again after an hour.
- It's an unofficial source: Yahoo doesn't publish it as an API and can change it or slow it
  down. If it stops working for you, get a free key at tiingo.com and put it in `.env` as
  `TIINGO_API_KEY`; Tiingo is then tried whenever Yahoo fails. `XRAY_PRICES=off` turns
  fetching off.
- Cash, and rows with a value but no share count, keep the value from the file. A price you
  type in for a holding wins until a newer market price comes.
- Only ticker symbols are sent to Yahoo or Tiingo, never amounts or share counts.

## Changing your holdings by hand

On the Positions tab, **Edit** on a holding changes its shares and cost basis (for cash, the
amount), **✕** takes it out, and the row under each account adds a holding. "Add a holding by
hand" at the bottom does the same for any account, and a new name starts a new account, so
you can skip importing altogether. Changed holdings are marked "changed by you".

The changes are saved in the data folder. A new holdings import for that account replaces
its holdings, hand changes included, since the file is the newer record.

## Hiding holdings and accounts

**Hide** on a holding or on an account's header leaves it out of everything: the total, the
stocks, sectors and themes, the focus card, the funds list, the CSV export and the loss
check. It stays on the Positions tab, greyed out, with **Show** to count it again, and the
summary says how many holdings are hidden and what they're worth, so a total is never
partial without saying so.

Tick **Retirement** on an account (an IRA or a 401(k), say), and a **Hide retirement
accounts** button appears at the top of the summary to hide or show them all at once.

What's hidden is saved in the data folder and stays hidden when you import that account
again. Buys in a hidden account still count toward the wash-sale warnings, since the IRS
counts them whether or not the app shows them.

## Where the fund holdings come from

| Source | What it gives | Cost and limits |
|---|---|---|
| **SEC Form N-PORT** (default) | The complete holdings of every US mutual fund and ETF, with each holding's share of the fund, its CUSIP and its asset type. | Free, no key. The SEC wants a name and email in the User-Agent (`SEC_USER_AGENT`) and at most 10 requests a second; the app waits 125 ms between requests. |
| **A holdings file you add** | Today's holdings, from the fund's own site (most issuers post a daily CSV). | Free. You download it and drop it on the Import tab. It beats the SEC data for that fund. |
| **OpenFIGI** | Tickers for the CUSIPs whose names didn't match the SEC's company list (40 per fund at most, biggest first). | Free. 25 requests a minute without a key, more with a free key. `OPENFIGI=off` skips it. |

What N-PORT can't do:
- **It's months old.** Funds file every month, but the SEC only makes the last month of each
  quarter public, about 60 days after it ends. So in late November the newest public holdings
  are usually from September 30. A stock's weight drifts with its price: after a big selloff
  NVIDIA's real weight in VOO today is lower than the filing says, and after a rally it's higher.
  Each fund shows its date, and anything over 150 days old is marked. For a fund where that
  matters, add the issuer's daily file.
- **QQQ and SPY don't file it.** They're unit investment trusts, which are exempt. The app
  looks QQQ through using **QQQM** (same Nasdaq-100 index, files N-PORT) and SPY using **VOO**
  (same S&P 500). Change these in `overrides/aliases.json`. DIA and any other fund the SEC
  has nothing for show up as "not looked through" until you add a file.
- **Funds of funds** (target-date funds, for example) list other funds as holdings. Those are
  counted as "Funds held by funds" and not opened up a second level.
- **Big trusts take a minute the first time.** The SEC files every fund of a trust (iShares
  has hundreds) under one number, so the app reads the top of each recent filing to find
  the right one. It remembers which filing is which, so that only happens once per trust.

Funds are refreshed when you open the page and their copy is more than a week old, or when
you press **Refresh fund data**.

## How companies, sectors and themes are worked out

- **Which company a holding is:** by its ticker when the filing gives one, then by its name
  against the SEC's list of every listed company ("NVIDIA Corp" and "NVIDIA CORP" match),
  then by CUSIP through OpenFIGI. Two share classes of one company (GOOGL and GOOG) add up
  to one Alphabet row. A holding that still doesn't match is listed by its name, and the
  Funds tab says what share of each fund was tied to a known company.
- **Sectors:** each company's SEC industry code (SIC), mapped onto the usual 11 sector names.
  SIC is older and coarser than the sectors index providers use, so a built-in list fixes the
  big ones it misplaces (Alphabet, Meta and Netflix as Communication Services; Visa, Mastercard
  and PayPal as Financials; and so on). Your own fixes go in `overrides/sectors.csv`
  (see `examples/`). Industry codes are looked up 150 companies per visit, biggest first, so
  a total-market fund's long tail fills in over a few visits.
- **Themes:** lists of tickers (plus, for Semiconductors, every company in SIC code 3674).
  A theme counts each member's whole exposure, so "AI" includes all of Microsoft, not only
  its AI business. The AI list is a judgment call; put your own in `overrides/themes.json`.

## The import

The importer doesn't depend on one exact layout. It finds the header row anywhere in the first
40 rows, matches the column names against the names brokers use (Symbol, Qty #, Shares,
Value $, Market Value, Price Paid $, Cost Basis, Total Gain $ …), and skips preambles, cash
sweeps, total rows, footers and option rows. After an import it shows which column each
number was read from.

| File | Checked? |
|---|---|
| **E*Trade portfolio download** (`Symbol, Last Price $, … Qty #, Price Paid $, … Total Gain $, … Value $`) | **Partly checked.** E*Trade publishes no spec for this file. Third-party guides (checked Nov 29, 2026) agree it comes from Accounts → Portfolio, one file per account, with symbol, quantity, price paid and market value; one lists the headers as `Symbol, Description, Quantity, Last Price, Market Value, Cost Basis, Gain/Loss`. Both header sets are tested. |
| **E*Trade transactions** (`TransactionDate, TransactionType, Symbol, Quantity, Price, Amount`) | **Partly checked.** One third-party guide lists those headers; another shows `Trade Date, Symbol, Action, Quantity, Price, Amount`. Both are tested. |
| **SoFi Invest** | **Not found.** I couldn't confirm that SoFi offers a holdings download. The page has a blank template (Symbol, Name, Shares, Market Value, Cost Basis) and a paste box (`NVDA 25 3750 4100`). If SoFi does give you a CSV, import it as is. |
| Generic files (Fidelity-, Schwab- or Vanguard-like headers, tab or semicolon separated) | Tested with made-up files in those shapes. |

A holdings file replaces that account's holdings. An activity file adds its buys and sells
for the wash-sale check; for an account with no holdings file it also works out the share
counts (first in, first out), and those positions need a price typed in before they count.

## The wash-sale check

A position is flagged when its value is below its cost basis. For each one the app checks:
- buys and dividend reinvestments of the same fund or stock in the last 30 days, in every
  account that has an activity file (and says which accounts it couldn't check);
- whether the same holding sits in another account, where a reinvestment or automatic buy in
  the 30 days after a sale would also count;
- other share classes of the same fund (VTI and VTSAX), which count as the same thing;
- other funds you hold on the same index (VOO and IVV, QQQ and QQQM), which the IRS hasn't
  ruled on, so it only says to ask a tax pro.

It's groundwork for a loss harvester, not tax advice. Your broker's gain/loss page and 1099-B
are the record, and buys in an IRA or a spouse's account count too.

## Commands

```
exposure-xray serve  [-sample] [-addr :8096]               the page
exposure-xray import -account "SoFi Invest" FILE...        import from the command line
exposure-xray report [-sample] [-focus NVDA] [-refresh]    print the biggest exposures
exposure-xray check                                        test the SEC connection
```

`-sample` runs with two made-up accounts, a stand-in SEC and stand-in prices, with no
network, in its own `data-sample` folder. The sample fund weights and prices are invented.

## Privacy

- Your files, prices and overrides stay in the data folder on your own computer. The only
  outside services are the SEC (it's sent fund and company numbers, never anything about
  you), OpenFIGI (it's sent CUSIPs of fund holdings) and Yahoo Finance or Tiingo (they're
  sent the tickers you hold, never amounts).
- `make run` listens only on your own computer. If you open it to other machines, set
  `XRAY_PASSWORD`, or anyone who can reach the port sees your holdings.
- The page loads no outside scripts, and sends a strict Content-Security-Policy.

## What's tested and what isn't

Tested here (`make test`): the importer on E*Trade-shaped, SoFi-template, activity, pasted
and generic files; the N-PORT parser on a filing laid out with the element names of a real
EDGAR filing; the SEC fund-ticker file format (checked against the real file's first rows and
its VOO row); finding a fund's newest filing in a trust that files for several funds; the
QQQ → QQQM look-alike; a holdings file beating the SEC data; the OpenFIGI request; the
exposure math (two share classes adding up, a fund in two accounts, cash and other asset
types, themes, sectors); the loss and wash-sale warnings; and the whole page and API in
sample mode, including the password; prices from a stand-in laid out like Yahoo's chart
answer (a stock, a mutual fund with no intraday price, an unknown symbol, a non-dollar price),
the Tiingo fallback, the 12-hour refresh, the one-hour retry and keeping the last good price;
pricing each holding (market, typed or imported, newest wins); and editing, adding and
removing holdings by hand, through the API and in the page; hiding holdings and accounts
(totals, views, gaps and losses leave them out, buys in them still count for wash sales,
hiding survives a new import, and the retirement switch).

**Not yet tried against the real services**, because the SEC, OpenFIGI and the brokers
couldn't be reached from where it was built: the live SEC downloads (including how long a
big trust's first scan takes), OpenFIGI, Yahoo Finance and Tiingo, and real E*Trade and SoFi
files. The first real run is the test. Run `exposure-xray check`
first; if a fund fails, its reason shows on the Funds tab.

## Layout

```
main.go                commands
internal/importer      broker CSVs and pasted lines → positions and trades
internal/sec           SEC lists, submissions and N-PORT parsing (rate limited)
internal/funds         fund look-through: your files, look-alikes, N-PORT, company matching, OpenFIGI
internal/classify      SIC → sector, built-in sector fixes, themes
internal/exposure      the adding-up, pricing, gaps, losses and wash-sale warnings
internal/prices        closing prices from Yahoo Finance (and Tiingo with a key), saved for 12 hours
internal/store         the data folder (plain JSON and CSV files)
internal/web           the page (index.html, no outside scripts) and the JSON API
internal/sample        made-up accounts, a stand-in SEC and stand-in prices
examples               sample overrides/themes.json, sectors.csv and aliases.json
```
