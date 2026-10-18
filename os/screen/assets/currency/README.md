# Currency icons

Small transparent PNGs of real coin and banknote faces for the LVGL screen
effects. Every image is a hand-checked photograph or official rendering of the
actual design, fetched from Wikimedia Commons by `fetch.py`; nothing here is
drawn or approximated.

## Layout and naming

```
<iso>/coin_<value>_<size>.png   size = 64 or 32 (square, circular alpha mask)
<iso>/note_<value>_<size>.png   size = width, 96 or 48 (aspect ratio kept)
manifest.json                   one entry per file + per-currency formatting data
fetch.py                        regenerates everything
```

`<value>` is in the currency's **minor unit**: US/CA/AU cents, euro cent,
pence, rappen, paise; for JPY and KRW (no minor unit in use) it is yen / won.
So `usd/coin_25_32.png` is a quarter, `eur/note_500_96.png` is a €5 note,
`jpy/note_10000_96.png` is ¥10,000, `chf/note_100000_96.png` is CHF 1000.

Coins are cropped to the coin's bounding circle with the background removed
(background-coloured pixels connected to the image border become transparent,
so holed yen coins and polygonal coins keep their real outline). Notes are
cropped to the note and left opaque.

## What face is shown

`manifest.json` records `face` for each file:

* **USD, JPY** - obverse (the portrait / design side).
* **EUR coins** - the common ("map") side.
* **GBP, CAD, AUD, INR coins** - the reverse (value / national design side),
  because the obverse effigy or emblem is identical on every denomination and
  therefore useless as an icon.
* **CHF coins** - the value side of the official Swissmint two-sided images.
* **Notes** - the front / obverse.

## `status: historic`

Where no *current* design exists on Commons under a free licence, a real but
older design of the same denomination is included and flagged
`"status": "historic"` in the manifest (filter it out if you only want current
designs):

* `usd/coin_5` - 1938-2004 profile Jefferson obverse (2006+ portrait not on Commons).
* `gbp/coin_1` ... `coin_50` - pre-2008 Ironside/Gardner reverses; `gbp/coin_100` - 1983 round pound (withdrawn 2017).
* `cad/note_*` - 1969-75 "Scenes of Canada" series (same colours as today's notes).
* `aud/note_500`, `note_1000`, `note_2000` - 1966-67 paper series.

## Not available (skipped)

Listed with reasons under `skipped` in the manifest. In short:

* **CNY** - nothing: PRC coins and notes are People's Bank of China copyright and Commons hosts no modern renminbi.
* **GBP** notes (Bank of England copyright) and the £2 coin.
* **USD** $1 coin (only reverses of the Sacagawea/Native American dollar are on Commons).
* **CAD** $2 (toonie); **AUD** 10c, 20c, $1, $2, $50, $100.

MXN, BRL, SEK, NOK, DKK, NZD and PLN were not attempted.

## Licences

Every file's Commons page URL, author, licence name/URL and usage terms are in
`manifest.json` (taken live from Commons' `extmetadata`, so re-running picks
up corrections). Most images are public domain, CC0, CC BY or CC BY-SA from
the photographers; CC BY / BY-SA items need attribution if redistributed.
The *design* of a coin or note is a separate right from the photograph, and
several issuers only *permit* reproduction rather than freely license it; the
per-currency `caveat` field summarises this:

* **EUR** - coin common sides: European Commission copyright, reproduction
  permitted (Communication 2001/C 318/03). Notes: ECB copyright, reproduction
  permitted under ECB/2003/4 and ECB/2003/5; the official images carry a
  faint "SPECIMEN" overprint.
* **CHF** - Swissmint / SNB official images are PD under Swiss law; SNB images
  also carry a "SPECIMEN" overprint.
* **INR** - RBI note images are under the Government Open Data License - India
  (GODL); also "SPECIMEN" overprinted.
* **KRW** - Bank of Korea images are hosted under Commons' `{{South Korean
  currency}}` tag (Bank of Korea reproduction rules, not a CC licence).
* **GBP, CAD, AUD** - coin designs are Crown copyright (Royal Mint / RCM /
  Royal Australian Mint) for 50 years; only expired-copyright or
  photographer-licensed images are used, current effigies are not available.
* **JPY** - Japan Mint / Bank of Japan designs; the photos are CC licensed.
  Japanese law restricts imitation of currency, not small-icon use.
* **USD** - US government works, public domain.

## Regenerating

```sh
python3 -m venv .venv && .venv/bin/pip install pillow numpy
.venv/bin/python -I fetch.py --originals /tmp/currency-originals
```

Downloads (<=1200 px renderings; SVG/TIFF/GIF sources are rasterised by
Commons) are cached in `--originals` and must not be committed. Use
`--only usd,eur` to limit currencies and `--no-download` to reprocess cached
originals after changing the cropping code. The script sets a proper
`User-Agent` and backs off on HTTP 429; Commons will throttle if you run it
repeatedly in quick succession.

To change or add an image, edit the `ITEMS` list in `fetch.py` (one Commons
file title per denomination, optional fractional `crop` for two-sided
images) and re-run.
