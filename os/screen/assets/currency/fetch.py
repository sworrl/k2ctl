#!/usr/bin/env python3
"""Fetch freely licensed coin/banknote images from Wikimedia Commons and turn them
into small transparent PNG icons for the k2ctl LVGL screen.

Usage:
    python3 -I fetch.py [--originals DIR] [--only usd,eur] [--no-download]

Requires Pillow and numpy (``pip install pillow numpy``).

Outputs (next to this script):
    <iso>/coin_<minor>_64.png, <iso>/coin_<minor>_32.png
    <iso>/note_<minor>_96.png, <iso>/note_<minor>_48.png
    manifest.json

Originals are cached in --originals (default: a sibling of the system temp dir)
and are deliberately not written into the repository.

Each ITEM below names one Commons file that was hand-checked against the real
design. Commons' own imageinfo/extmetadata is used for the licence/author
fields of the manifest, so re-running picks up any licence corrections made
on Commons.
"""
import argparse
import html
import json
import os
import re
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

import numpy as np
from PIL import Image, ImageFilter

UA = "k2screen-currency/1.0 (contact: agent.jearl@gmail.com)"
API = "https://commons.wikimedia.org/w/api.php"
HERE = os.path.dirname(os.path.abspath(__file__))
THUMB_WIDTH = 1200          # we ask Commons for a <=1200 px rendering (also rasterises SVG/TIFF/GIF)
COIN_SIZES = (64, 32)
NOTE_WIDTHS = (96, 48)

# ---------------------------------------------------------------------------
# Currency metadata (formatting as commonly written in the home country)
# ---------------------------------------------------------------------------
CURRENCIES = {
    "usd": {"name": "US dollar", "symbol": "$", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "$1,234.56"},
    "eur": {"name": "Euro", "symbol": "€", "minor_per_major": 100, "symbol_placement": "suffix",
            "decimal_separator": ",", "thousands_separator": ".", "example": "1.234,56 €",
            "note": "Placement/separators vary by country; this is the most common continental style (Ireland uses €1,234.56)."},
    "gbp": {"name": "Pound sterling", "symbol": "£", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "£1,234.56"},
    "jpy": {"name": "Japanese yen", "symbol": "¥", "minor_per_major": 1, "symbol_placement": "prefix",
            "decimal_separator": None, "thousands_separator": ",", "example": "¥1,234"},
    "cad": {"name": "Canadian dollar", "symbol": "$", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "$1,234.56",
            "note": "French-Canadian style is 1 234,56 $ (suffix, comma decimal)."},
    "aud": {"name": "Australian dollar", "symbol": "$", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "$1,234.56"},
    "chf": {"name": "Swiss franc", "symbol": "CHF", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": "’", "example": "CHF 1’234.56",
            "note": "Also written Fr. 1'234.56; apostrophe (or thin space) groups thousands."},
    "cny": {"name": "Renminbi (Chinese yuan)", "symbol": "¥", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "¥1,234.56",
            "note": "1 yuan = 10 jiao = 100 fen; minor unit used here is the fen."},
    "inr": {"name": "Indian rupee", "symbol": "₹", "minor_per_major": 100, "symbol_placement": "prefix",
            "decimal_separator": ".", "thousands_separator": ",", "example": "₹12,34,567.00",
            "note": "Indian grouping: first group of three, then groups of two (lakh/crore)."},
    "krw": {"name": "South Korean won", "symbol": "₩", "minor_per_major": 1, "symbol_placement": "prefix",
            "decimal_separator": None, "thousands_separator": ",", "example": "₩1,234"},
}

# ---------------------------------------------------------------------------
# Items. value = minor units. face = which side the image shows.
# status: "current" (circulating design) or "historic" (real coin/note of that
# denomination but an older design, used because no current design is on Commons
# under a free licence). crop = fractional (x0, y0, x1, y1) box for two-sided images.
# ---------------------------------------------------------------------------
ITEMS = [
    # ---- USD -------------------------------------------------------------
    dict(iso="usd", kind="coin", value=1, name="1 cent (Lincoln Shield cent)", face="obverse",
         title="File:2025 Lincoln cent obverse, uncirculated, Philadelphia mint.jpg"),
    dict(iso="usd", kind="coin", value=5, name="5 cents (Jefferson nickel)", face="obverse", status="historic",
         title="File:Jefferson-Nickel-Unc-Obv.jpg",
         note="Felix Schlag profile obverse used 1938-2004; the 2006-present forward-facing portrait is not on Commons."),
    dict(iso="usd", kind="coin", value=10, name="10 cents (Roosevelt dime)", face="obverse",
         title="File:Dime Obverse 13.png"),
    dict(iso="usd", kind="coin", value=25, name="25 cents (Washington quarter, 2022+ obverse)", face="obverse",
         title="File:2022 Washington quarter obverse.jpeg"),
    dict(iso="usd", kind="coin", value=50, name="50 cents (Kennedy half dollar)", face="obverse",
         title="File:US Half Dollar Obverse 2015.png"),
    dict(iso="usd", kind="note", value=100, name="$1 Federal Reserve Note", face="obverse",
         title="File:Obverse of the series 2021 $1 Federal Reserve Note.jpg"),
    dict(iso="usd", kind="note", value=200, name="$2 Federal Reserve Note", face="obverse",
         title="File:US $2 obverse-high.jpg"),
    dict(iso="usd", kind="note", value=500, name="$5 Federal Reserve Note", face="obverse",
         title="File:Obverse of the series 2021 $5 Federal Reserve Note.jpg"),
    dict(iso="usd", kind="note", value=1000, name="$10 Federal Reserve Note", face="obverse",
         title="File:Obverse of the series 2021 $10 Federal Reserve Note.jpg"),
    dict(iso="usd", kind="note", value=2000, name="$20 Federal Reserve Note", face="obverse",
         title="File:Obverse of the series 2017A $20 Federal Reserve Note.jpg"),
    dict(iso="usd", kind="note", value=5000, name="$50 Federal Reserve Note", face="obverse",
         title="File:Obverse of the $50 Federal Reserve Note.jpg"),
    dict(iso="usd", kind="note", value=10000, name="$100 Federal Reserve Note", face="obverse",
         title="File:Obverse of the $100 Federal Reserve Note.jpg"),

    # ---- EUR (common side) -----------------------------------------------
    dict(iso="eur", kind="coin", value=1, name="1 euro cent", face="common side",
         title="File:Euro 1 cent.gif"),
    dict(iso="eur", kind="coin", value=2, name="2 euro cent", face="common side",
         title="File:Euro 2 cent.gif"),
    dict(iso="eur", kind="coin", value=5, name="5 euro cent", face="common side",
         title="File:Euro 5 cent (Common face) (5131629928).jpg"),
    dict(iso="eur", kind="coin", value=10, name="10 euro cent (2007 map)", face="common side",
         title="File:10 Euro Common (New Design) (5115768947).jpg"),
    dict(iso="eur", kind="coin", value=20, name="20 euro cent (2007 map)", face="common side",
         title="File:Euro 20 cents (New Design) (5106285918).jpg"),
    dict(iso="eur", kind="coin", value=50, name="50 euro cent (2007 map)", face="common side",
         title="File:Euro 50 cent common face (New Design) (5128333845).jpg"),
    dict(iso="eur", kind="coin", value=100, name="1 euro", face="common side",
         title="File:Reverso 1 euro.jpg"),
    dict(iso="eur", kind="coin", value=200, name="2 euro", face="common side",
         title="File:2 euro stempelglans 1.jpg", crop=(0.155, 0.135, 0.865, 0.845),
         note="Photographed on textured leather; manual crop to the coin."),
    dict(iso="eur", kind="note", value=500, name="5 euro (Europa series)", face="obverse",
         title="File:EUR 5 obverse 2nd series.jpg"),
    dict(iso="eur", kind="note", value=1000, name="10 euro (Europa series)", face="obverse",
         title="File:EUR 10 obverse (2014 issue).png"),
    dict(iso="eur", kind="note", value=2000, name="20 euro (Europa series)", face="obverse",
         title="File:The Europa series 20 € obverse side.jpg"),
    dict(iso="eur", kind="note", value=5000, name="50 euro (Europa series)", face="obverse",
         title="File:The Europa series 50 € obverse side.png"),
    dict(iso="eur", kind="note", value=10000, name="100 euro (Europa series)", face="obverse",
         title="File:The Europa series 100 € obverse side.jpg"),
    dict(iso="eur", kind="note", value=20000, name="200 euro (Europa series)", face="obverse",
         title="File:The Europa series 200 € obverse side.jpg"),

    # ---- GBP (reverses: the obverse effigy is identical on every coin; Crown
    #      copyright keeps current effigies/reverses off Commons) ----------
    dict(iso="gbp", kind="coin", value=1, name="1 penny (portcullis reverse, 1971-2008)", face="reverse", status="historic",
         title="File:One Penny 01.jpg", note="Ironside portcullis reverse; replaced by the Royal Shield segment in 2008."),
    dict(iso="gbp", kind="coin", value=2, name="2 pence (Prince of Wales feathers reverse, 1971-2008)", face="reverse", status="historic",
         title="File:Two Pence 01.jpg"),
    dict(iso="gbp", kind="coin", value=5, name="5 pence (thistle reverse, 1968-2008)", face="reverse", status="historic",
         title="File:Five New Pence.jpg"),
    dict(iso="gbp", kind="coin", value=10, name="10 pence (lion reverse, 1968-2008)", face="reverse", status="historic",
         title="File:Ten New Pence.jpg"),
    dict(iso="gbp", kind="coin", value=20, name="20 pence (crowned rose reverse, 1982-2008)", face="reverse", status="historic",
         title="File:وجه العشرون بنس 1989.jpg"),
    dict(iso="gbp", kind="coin", value=50, name="50 pence (Britannia reverse, 1969-2008)", face="reverse", status="historic",
         title="File:Fifty Pence 01.jpg"),
    dict(iso="gbp", kind="coin", value=100, name="£1 (round pound, 1983, Machin obverse)", face="obverse", status="historic",
         title="File:One Pound 1983 obverse.jpg", note="Round pound withdrawn 2017; the 12-sided £1 is not on Commons."),

    # ---- JPY (design side = Japanese 'obverse') --------------------------
    dict(iso="jpy", kind="coin", value=1, name="1 yen (young tree)", face="obverse",
         title="File:1 Yen Rückseite.jpg"),
    dict(iso="jpy", kind="coin", value=5, name="5 yen (rice ear)", face="obverse",
         title="File:5 Yen Heisei.png"),
    dict(iso="jpy", kind="coin", value=10, name="10 yen (Byodo-in Phoenix Hall)", face="obverse",
         title="File:10 Yen Showa obverse.png"),
    dict(iso="jpy", kind="coin", value=50, name="50 yen (chrysanthemum)", face="obverse",
         title="File:50 Yen - Shōwa (52778051248).jpg"),
    dict(iso="jpy", kind="coin", value=100, name="100 yen (cherry blossom)", face="obverse",
         title="File:Moeda de 100 ienes 1989.jpg"),
    dict(iso="jpy", kind="coin", value=500, name="500 yen (2021 bicolour clad, paulownia)", face="obverse",
         title="File:New 500 yen bicolorclad obverse.jpg"),
    dict(iso="jpy", kind="note", value=1000, name="1000 yen (Series F, 2024, Kitasato)", face="obverse",
         title="File:Series F 1K Yen Bank of Japan note - obverse.jpg"),
    dict(iso="jpy", kind="note", value=2000, name="2000 yen (Series D, Shureimon)", face="obverse",
         title="File:2000 yen banknote (Series D), obverse.png"),
    dict(iso="jpy", kind="note", value=5000, name="5000 yen (Series F, 2024, Tsuda)", face="obverse",
         title="File:Series F 5K Yen Bank of Japan note - obverse.jpg"),
    dict(iso="jpy", kind="note", value=10000, name="10000 yen (Series F, 2024, Shibusawa)", face="obverse",
         title="File:Series F 10K Yen Bank of Japan note - obverse.jpg"),

    # ---- CAD (reverses; Royal Canadian Mint obverses not on Commons) -----
    dict(iso="cad", kind="coin", value=5, name="5 cents (beaver)", face="reverse",
         title="File:1987 Canada 5 cents (5222830658).jpg"),
    dict(iso="cad", kind="coin", value=10, name="10 cents (Bluenose)", face="reverse",
         title="File:1977 Canada 10 cents (5198403999).jpg"),
    dict(iso="cad", kind="coin", value=25, name="25 cents (caribou)", face="reverse",
         title="File:2006 Canada 25 cents (5203940648).jpg"),
    dict(iso="cad", kind="coin", value=100, name="$1 (loonie)", face="reverse",
         title="File:CreativeTools.se - PackshotCreator - Canada Dollar (5078505486).jpg"),
    dict(iso="cad", kind="note", value=500, name="$5 (1972 Scenes of Canada series)", face="obverse", status="historic",
         title="File:Bc-48a 1972 $5 note front.jpg", note="Current Frontier polymer series is Bank of Canada copyright."),
    dict(iso="cad", kind="note", value=1000, name="$10 (1971 Scenes of Canada series)", face="obverse", status="historic",
         title="File:Bc-49a 1971 $10 note front.jpg"),
    dict(iso="cad", kind="note", value=2000, name="$20 (1969 Scenes of Canada series)", face="obverse", status="historic",
         title="File:Bc-50a 1969 $20 note front.jpg"),
    dict(iso="cad", kind="note", value=5000, name="$50 (1975 Scenes of Canada series)", face="obverse", status="historic",
         title="File:Bc-51a 1975 $50 note front.jpg"),
    dict(iso="cad", kind="note", value=10000, name="$100 (1975 Scenes of Canada series)", face="obverse", status="historic",
         title="File:Bc-52a 1975 $100 note front.jpg"),

    # ---- AUD -------------------------------------------------------------
    dict(iso="aud", kind="coin", value=5, name="5 cents (echidna)", face="reverse",
         title="File:Australian 5 cent piece Scan.jpg"),
    dict(iso="aud", kind="coin", value=50, name="50 cents (dodecagonal, coat of arms)", face="reverse",
         title="File:Australian fifty-cent coin reverse.jpg"),
    dict(iso="aud", kind="note", value=500, name="$5 (1967 paper series)", face="obverse", status="historic",
         title="File:Australian $5 - original series - obverse.jpg", note="Current polymer notes are RBA copyright."),
    dict(iso="aud", kind="note", value=1000, name="$10 (1966 paper series)", face="obverse", status="historic",
         title="File:Australian $10 - original series - obverse.png"),
    dict(iso="aud", kind="note", value=2000, name="$20 (1966 paper series)", face="obverse", status="historic",
         title="File:Australian $20 - original series - obverse.jpg"),

    # ---- CHF (Swissmint official images show value side | portrait side) -
    dict(iso="chf", kind="coin", value=5, name="5 Rappen", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Fünfrappen.jpg"),
    dict(iso="chf", kind="coin", value=10, name="10 Rappen", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Zehnrappen.jpg"),
    dict(iso="chf", kind="coin", value=20, name="20 Rappen", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Zwanzigrappen.jpg"),
    dict(iso="chf", kind="coin", value=50, name="1/2 Franken (50 Rappen)", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Fünfzigrappen.jpg"),
    dict(iso="chf", kind="coin", value=100, name="1 Franken", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Einfranken.jpg"),
    dict(iso="chf", kind="coin", value=200, name="2 Franken", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Zweifranken.jpg"),
    dict(iso="chf", kind="coin", value=500, name="5 Franken", face="value side", crop=(0, 0, 0.5, 1),
         title="File:Fünffranken.jpg"),
    dict(iso="chf", kind="note", value=1000, name="10 francs (9th series)", face="front",
         title="File:CHF 10 9 front.jpg"),
    dict(iso="chf", kind="note", value=2000, name="20 francs (9th series)", face="front",
         title="File:CHF 20 9 front.jpg"),
    dict(iso="chf", kind="note", value=5000, name="50 francs (9th series)", face="front",
         title="File:CHF 50 9 front.jpg"),
    dict(iso="chf", kind="note", value=10000, name="100 francs (9th series)", face="front",
         title="File:CHF 100 9 front.jpg"),
    dict(iso="chf", kind="note", value=20000, name="200 francs (9th series)", face="front",
         title="File:CHF 200 9 front.jpg"),
    dict(iso="chf", kind="note", value=100000, name="1000 francs (9th series)", face="front",
         title="File:CHF 1000 9 front.jpg"),

    # ---- INR (value side; the lion-capital obverse is identical on all) --
    dict(iso="inr", kind="coin", value=100, name="1 rupee (2011 rupee-symbol series)", face="reverse",
         title="File:Indian 1 rupee coin (reverse.png"),
    dict(iso="inr", kind="coin", value=200, name="2 rupees (2019 grain series)", face="reverse",
         title="File:Rupees 2 Grain Series coin reverse .png"),
    dict(iso="inr", kind="coin", value=500, name="5 rupees (2019 grain series)", face="reverse",
         title="File:Rupees 5 Grain Series coin reverse.png"),
    dict(iso="inr", kind="coin", value=1000, name="10 rupees (2019 grain series, bimetallic)", face="reverse",
         title="File:Rupees 10 Grain Series coin Obverse.png"),
    dict(iso="inr", kind="coin", value=2000, name="20 rupees (2019 grain series, 12-sided)", face="reverse",
         title="File:Rupees 20 Grain Series coin.png"),
    dict(iso="inr", kind="note", value=1000, name="10 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India new 10 INR, MG series, 2018, obverse.jpg"),
    dict(iso="inr", kind="note", value=2000, name="20 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India new 20 INR, MG series, 2019, obverse.jpg"),
    dict(iso="inr", kind="note", value=5000, name="50 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India new 50 INR, MG series, 2018, obverse.jpg"),
    dict(iso="inr", kind="note", value=10000, name="100 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India new 100 INR, Mahatma Gandhi New Series, 2018, obverse.png"),
    dict(iso="inr", kind="note", value=20000, name="200 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India, 200 INR, 2018, obverse.jpg"),
    dict(iso="inr", kind="note", value=50000, name="500 rupees (Mahatma Gandhi New Series)", face="obverse",
         title="File:India new 500 INR, MG series, 2016, obverse.jpg"),

    # ---- KRW (Bank of Korea official images; small but clean) ------------
    dict(iso="krw", kind="coin", value=10, name="10 won (2006, Dabotap pagoda)", face="obverse",
         title="File:10 won 2006 obverse.jpeg"),
    dict(iso="krw", kind="coin", value=50, name="50 won (rice ear)", face="obverse",
         title="File:50 won 1983 obverse.jpeg"),
    dict(iso="krw", kind="coin", value=100, name="100 won (Yi Sun-sin)", face="obverse",
         title="File:100 won 1983 obverse.jpeg"),
    dict(iso="krw", kind="coin", value=500, name="500 won (red-crowned crane)", face="obverse",
         title="File:500 won 1982 obverse.jpeg"),
    dict(iso="krw", kind="note", value=1000, name="1000 won (2007 series, Yi Hwang)", face="obverse",
         title="File:1000 KRW 2009 ob.jpg"),
    dict(iso="krw", kind="note", value=5000, name="5000 won (2006 series, Yi I)", face="obverse",
         title="File:5000 won serieV obverse.jpeg"),
    dict(iso="krw", kind="note", value=10000, name="10000 won (2007 series, Sejong)", face="obverse",
         title="File:10000 won serieVI obverse.jpeg"),
    dict(iso="krw", kind="note", value=50000, name="50000 won (2009, Shin Saimdang)", face="obverse",
         title="File:50000 KRW 2009 ob.jpg"),
]

# Denominations requested but not available on Commons under a free licence.
SKIPPED = [
    dict(iso="usd", kind="coin", value=100, name="$1 coin (Sacagawea / Native American dollar)",
         reason="Only reverses of the Sacagawea/Native American dollar are on Commons; no obverse found."),
    dict(iso="gbp", kind="coin", value=200, name="£2 coin",
         reason="No standard bimetallic £2 on Commons; current UK coin designs are Crown copyright (Royal Mint)."),
    dict(iso="gbp", kind="note", value=500, name="£5 note", reason="Bank of England notes are copyright; not hosted on Commons."),
    dict(iso="gbp", kind="note", value=1000, name="£10 note", reason="Bank of England notes are copyright; not hosted on Commons."),
    dict(iso="gbp", kind="note", value=2000, name="£20 note", reason="Bank of England notes are copyright; not hosted on Commons."),
    dict(iso="gbp", kind="note", value=5000, name="£50 note", reason="Bank of England notes are copyright; not hosted on Commons."),
    dict(iso="cad", kind="coin", value=200, name="$2 coin (toonie)",
         reason="No isolated toonie image on Commons (RCM designs are copyright)."),
    dict(iso="aud", kind="coin", value=10, name="10 cents", reason="No free image; post-1966 RAM designs/effigies are Crown copyright."),
    dict(iso="aud", kind="coin", value=20, name="20 cents", reason="No free image; post-1966 RAM designs/effigies are Crown copyright."),
    dict(iso="aud", kind="coin", value=100, name="$1 coin", reason="No free image; 1984 design still under Crown copyright."),
    dict(iso="aud", kind="coin", value=200, name="$2 coin", reason="No free image; 1988 design still under Crown copyright."),
    dict(iso="aud", kind="note", value=5000, name="$50 note", reason="Only 1973+ designs exist; none free on Commons."),
    dict(iso="aud", kind="note", value=10000, name="$100 note", reason="Only 1984+ designs exist; none free on Commons."),
    dict(iso="cny", kind="coin", value=10, name="1 jiao coin", reason="PRC currency is copyright (People's Bank of China); Commons hosts no modern renminbi."),
    dict(iso="cny", kind="coin", value=50, name="5 jiao coin", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="coin", value=100, name="1 yuan coin", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=100, name="1 yuan note", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=500, name="5 yuan note", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=1000, name="10 yuan note", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=2000, name="20 yuan note", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=5000, name="50 yuan note", reason="PRC currency is copyright; not on Commons."),
    dict(iso="cny", kind="note", value=10000, name="100 yuan note", reason="PRC currency is copyright; not on Commons."),
]

# Licence caveats per currency (design copyright is separate from the photo licence).
CAVEATS = {
    "usd": "US coin and note designs are works of the US federal government (public domain).",
    "eur": "Common-side coin designs are copyright of the European Commission (reproduction permitted per Commission communication 2001/C 318/03). Banknote images are ECB copyright, reproduction permitted under ECB decisions ECB/2003/4 and ECB/2003/5 (not a CC licence).",
    "gbp": "UK coin designs are Crown copyright (Royal Mint) for 50 years from issue; the pre-2008 reverses used here are hosted on Commons under the photographers' CC licences. Bank of England notes are not freely licensed.",
    "jpy": "Japanese coin designs are Japan Mint / Ministry of Finance works; Series F notes are Bank of Japan designs. Commons hosts them under the photographers' CC licences or as PD; the designs themselves remain subject to Japanese law on currency imitation.",
    "cad": "Royal Canadian Mint coin designs and Bank of Canada notes are Crown copyright; coin photos are hosted under CC licences, the 1969-75 notes are public domain (Crown copyright expired).",
    "aud": "Australian coin/note designs are Commonwealth Crown copyright for 50 years; only expired-copyright items (1966-67 designs) are included.",
    "chf": "Swissmint and Swiss National Bank images are public domain under Swiss law (official works). SNB images carry a SPECIMEN overlay.",
    "inr": "Reserve Bank of India images are released under the Government Open Data License - India (GODL); coin photos are CC/CC0 from uploaders.",
    "krw": "Bank of Korea images are hosted on Commons under the {{South Korean currency}} tag (reproduction permitted under Bank of Korea rules, not a CC licence).",
    "cny": "No free images; PRC currency is copyright of the People's Bank of China.",
}


# ---------------------------------------------------------------------------
# Commons access
# ---------------------------------------------------------------------------
def _get(url, binary=False):
    for attempt in range(8):
        try:
            req = urllib.request.Request(url, headers={"User-Agent": UA})
            with urllib.request.urlopen(req, timeout=120) as r:
                data = r.read()
            return data if binary else json.loads(data.decode())
        except urllib.error.HTTPError as e:
            if e.code == 429 and attempt < 7:
                time.sleep(10 * (attempt + 1))
                continue
            raise
    raise RuntimeError("unreachable")


def api(params):
    params = dict(params, format="json")
    return _get(API + "?" + urllib.parse.urlencode(params))


def strip_html(s):
    return html.unescape(re.sub(r"<[^>]+>", "", str(s) if s is not None else "")).strip()


def imageinfo(titles):
    """Return {requested_title: info} with urls and licence metadata."""
    out = {}
    for i in range(0, len(titles), 20):
        chunk = titles[i:i + 20]
        d = api({"action": "query", "titles": "|".join(chunk), "prop": "imageinfo",
                 "iiprop": "url|size|mime|extmetadata", "iiurlwidth": THUMB_WIDTH})
        q = d.get("query", {})
        norm = {n["to"]: n["from"] for n in q.get("normalized", [])}
        for p in q.get("pages", {}).values():
            req_title = norm.get(p["title"], p["title"])
            if "missing" in p or not p.get("imageinfo"):
                out[req_title] = None
                continue
            ii = p["imageinfo"][0]
            em = {k: strip_html(v.get("value")) for k, v in ii.get("extmetadata", {}).items()}
            out[req_title] = {
                "commons_title": p["title"],
                "page_url": ii.get("descriptionurl"),
                "original_url": ii.get("url"),
                "download_url": ii.get("thumburl") or ii.get("url"),
                "width": ii.get("width"), "height": ii.get("height"), "mime": ii.get("mime"),
                "licence": em.get("LicenseShortName") or em.get("UsageTerms") or "",
                "licence_url": em.get("LicenseUrl") or "",
                "usage_terms": em.get("UsageTerms") or "",
                "author": em.get("Artist") or "",
                "credit": em.get("Credit") or "",
                "attribution_required": em.get("AttributionRequired") or "",
            }
        time.sleep(1)
    return out


def download(url, dest):
    if os.path.exists(dest) and os.path.getsize(dest) > 0:
        return dest
    data = _get(url, binary=True)
    with open(dest, "wb") as f:
        f.write(data)
    time.sleep(1.5)
    return dest


# ---------------------------------------------------------------------------
# Image processing
# ---------------------------------------------------------------------------
def _otsu(values):
    hist, edges = np.histogram(values, bins=256)
    hist = hist.astype(float)
    total = hist.sum()
    sum_all = (hist * np.arange(256)).sum()
    best, thr, w_b, sum_b = 0.0, 0, 0.0, 0.0
    for i in range(256):
        w_b += hist[i]
        if w_b == 0:
            continue
        w_f = total - w_b
        if w_f == 0:
            break
        sum_b += i * hist[i]
        m_b, m_f = sum_b / w_b, (sum_all - sum_b) / w_f
        var = w_b * w_f * (m_b - m_f) ** 2
        if var > best:
            best, thr = var, i
    return edges[thr]


def _bg_like(im):
    """Boolean map of pixels that look like the border (background) colour."""
    rgb = np.asarray(im.convert("RGB")).astype(np.int16)
    h, w = rgb.shape[:2]
    b = max(2, int(min(h, w) * 0.03))
    border = np.concatenate([rgb[:b].reshape(-1, 3), rgb[-b:].reshape(-1, 3),
                             rgb[:, :b].reshape(-1, 3), rgb[:, -b:].reshape(-1, 3)])
    bg = np.median(border, axis=0)
    spread = np.percentile(np.abs(border - bg).sum(axis=1), 90)
    dist = np.abs(rgb - bg).sum(axis=2)
    # Conservative threshold: anything clearly unlike the border colour is coin.
    # Drop shadows on white backgrounds are then clipped by the bounding circle.
    thr = min(max(30.0, spread * 1.5), 120.0)
    return dist <= thr


def _foreground_mask(im):
    """Boolean mask of foreground pixels.

    Uses the alpha channel when the source already has transparency. Otherwise
    pixels that look like the border colour *and* are connected to the image
    border (or to the centre, for holed coins) count as background; everything
    else, including background-coloured detail inside the coin, is foreground.
    """
    if im.mode in ("RGBA", "LA") and np.array(im.getchannel("A")).min() < 128:
        return np.array(im.getchannel("A")) > 64
    w, h = im.size
    scale = min(1.0, 400 / max(w, h))
    small = im.convert("RGB").resize((max(1, int(w * scale)), max(1, int(h * scale))), Image.BILINEAR)
    bgl = _bg_like(small)
    sh, sw = bgl.shape
    # Erode the background map a little so the fill cannot leak into the coin
    # through thin gaps where the rim happens to match the background colour.
    ERODE = 3
    bgl_img = Image.fromarray(np.where(bgl, 255, 0).astype(np.uint8))
    bgl_er = np.array(bgl_img.filter(ImageFilter.MinFilter(2 * ERODE + 1))) > 127
    # Seeds: the whole image border, plus the centre (for holed coins).
    reach = np.zeros_like(bgl)
    reach[0, :] = reach[-1, :] = reach[:, 0] = reach[:, -1] = True
    reach[sh // 2, sw // 2] = True
    reach &= bgl
    # Iterative 4-neighbour flood fill constrained to (eroded) background pixels.
    while True:
        grown = reach.copy()
        grown[1:, :] |= reach[:-1, :]
        grown[:-1, :] |= reach[1:, :]
        grown[:, 1:] |= reach[:, :-1]
        grown[:, :-1] |= reach[:, 1:]
        grown &= bgl_er
        grown |= reach
        if np.array_equal(grown, reach):
            break
        reach = grown
    # Grow the reached region back out by the erosion radius, within the un-eroded map.
    reach_img = Image.fromarray(np.where(reach, 255, 0).astype(np.uint8))
    reach = (np.array(reach_img.filter(ImageFilter.MaxFilter(2 * ERODE + 1))) > 127) & bgl
    fg_small = ~reach
    fg = Image.fromarray(np.where(fg_small, 255, 0).astype(np.uint8)).resize((w, h), Image.BILINEAR)
    return np.array(fg) > 127


def _bbox(mask, min_cov):
    h, w = mask.shape
    rows = np.where(mask.sum(axis=1) > min_cov * w)[0]
    cols = np.where(mask.sum(axis=0) > min_cov * h)[0]
    if len(rows) == 0 or len(cols) == 0:
        return None
    return cols[0], rows[0], cols[-1] + 1, rows[-1] + 1


def _apply_crop(im, crop):
    if not crop:
        return im
    w, h = im.size
    return im.crop((int(crop[0] * w), int(crop[1] * h), int(crop[2] * w), int(crop[3] * h)))


def process_coin(src, outputs, crop=None):
    im = Image.open(src)
    im.load()
    im = _apply_crop(im, crop).convert("RGBA")
    w, h = im.size
    mask = _foreground_mask(im)
    # Rows/columns must be at least 25% covered to count: this drops drop-shadows,
    # watermarks and stray specks. A circle's chord is >25% of its diameter for
    # 97% of its radius, so the radius is scaled back up by ~1/0.968 below.
    box = _bbox(mask, 0.25)
    if box:
        x0, y0, x1, y1 = box
        bw, bh = x1 - x0, y1 - y0
        ok = bw > 0.3 * w and bh > 0.3 * h and 0.8 < bw / bh < 1.25
    else:
        ok = False
    if not ok:  # fall back to the circle inscribed in the image
        x0, y0, x1, y1 = 0, 0, w, h
        bw, bh = w, h
        mask = np.ones((h, w), dtype=bool)
    cx, cy = (x0 + x1) / 2, (y0 + y1) / 2
    r = max(bw, bh) / 2 * (1.03 if ok else 1.0)
    side = int(round(2 * r))
    # Alpha = source alpha (if any) AND foreground mask, slightly dilated so coin
    # rims are not eaten, then clipped to the bounding circle.
    fg = Image.fromarray(np.where(mask, 255, 0).astype(np.uint8)).filter(ImageFilter.MaxFilter(5))
    alpha_src = Image.fromarray(np.minimum(np.array(im.getchannel("A")), np.array(fg)).astype(np.uint8))
    im.putalpha(alpha_src)
    sq = Image.new("RGBA", (side, side), (0, 0, 0, 0))
    sq.paste(im, (int(round(side / 2 - cx)), int(round(side / 2 - cy))))
    from PIL import ImageDraw
    for size in outputs:
        ss = size * 4
        big = sq.resize((ss, ss), Image.LANCZOS)
        circle = Image.new("L", (ss, ss), 0)
        ImageDraw.Draw(circle).ellipse((1, 1, ss - 2, ss - 2), fill=255)
        alpha = Image.fromarray(np.minimum(np.array(circle), np.array(big.getchannel("A"))).astype(np.uint8))
        big.putalpha(alpha)
        small = big.resize((size, size), Image.LANCZOS)
        small.save(outputs[size], optimize=True)


def process_note(src, outputs, crop=None):
    im = Image.open(src)
    im.load()
    im = _apply_crop(im, crop).convert("RGBA")
    w, h = im.size
    mask = _foreground_mask(im)
    box = _bbox(mask, 0.15)
    if box:
        x0, y0, x1, y1 = box
        if (x1 - x0) > 0.5 * w and (y1 - y0) > 0.5 * h:
            im = im.crop((x0, y0, x1, y1))
    w, h = im.size
    for width in outputs:
        height = max(1, int(round(h * width / w)))
        small = im.resize((width, height), Image.LANCZOS)
        if np.array(small.getchannel("A")).min() > 200:
            small.putalpha(255)
        small.save(outputs[width], optimize=True)


# ---------------------------------------------------------------------------
def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--originals", default=os.path.join(tempfile.gettempdir(), "k2-currency-originals"))
    ap.add_argument("--only", default="", help="comma-separated ISO codes")
    ap.add_argument("--no-download", action="store_true", help="reuse cached originals only")
    args = ap.parse_args()
    os.makedirs(args.originals, exist_ok=True)
    only = {s.strip().lower() for s in args.only.split(",") if s.strip()}
    items = [it for it in ITEMS if not only or it["iso"] in only]

    # Metadata (licence, author, URLs) is always fetched; --no-download only
    # skips fetching the image bytes when a cached original exists.
    infos = imageinfo([it["title"] for it in items])
    manifest_files, failures = [], []
    for it in items:
        info = infos.get(it["title"])
        if info is None:
            failures.append((it, "not found on Commons"))
            continue
        cache = os.path.join(args.originals, re.sub(r"[^\w.\-]+", "_", it["title"][5:]))
        ext = os.path.splitext(urllib.parse.urlparse(info["download_url"]).path)[1] or ".bin"
        cache = os.path.splitext(cache)[0] + ext
        if args.no_download and not os.path.exists(cache):
            failures.append((it, "no cached original"))
            continue
        try:
            download(info["download_url"], cache)
        except Exception as e:
            failures.append((it, f"download failed: {e}"))
            continue
        outdir = os.path.join(HERE, it["iso"])
        os.makedirs(outdir, exist_ok=True)
        try:
            if it["kind"] == "coin":
                outs = {s: os.path.join(outdir, f"coin_{it['value']}_{s}.png") for s in COIN_SIZES}
                process_coin(cache, outs, it.get("crop"))
            else:
                outs = {s: os.path.join(outdir, f"note_{it['value']}_{s}.png") for s in NOTE_WIDTHS}
                process_note(cache, outs, it.get("crop"))
        except Exception as e:
            failures.append((it, f"processing failed: {e}"))
            continue
        for size, path in outs.items():
            entry = {
                "file": os.path.relpath(path, HERE),
                "currency": it["iso"],
                "kind": it["kind"],
                "value_minor": it["value"],
                "size_px": size,
                "display_name": it["name"],
                "face": it.get("face", "obverse"),
                "status": it.get("status", "current"),
                "source_page": info["page_url"] if info else None,
                "original_file": it["title"],
                "author": info["author"] if info else None,
                "licence": info["licence"] if info else None,
                "licence_url": info["licence_url"] if info else None,
                "usage_terms": info["usage_terms"] if info else None,
            }
            if it.get("note"):
                entry["note"] = it["note"]
            manifest_files.append(entry)
        print(f"ok   {it['iso']} {it['kind']} {it['value']:>7}  {it['title']}")

    for it, why in failures:
        print(f"FAIL {it['iso']} {it['kind']} {it['value']:>7}  {it['title']}: {why}", file=sys.stderr)

    manifest = {
        "generated_by": "fetch.py (Wikimedia Commons API)",
        "source": "https://commons.wikimedia.org/",
        "coin_sizes_px": list(COIN_SIZES),
        "note_widths_px": list(NOTE_WIDTHS),
        "naming": "<iso>/<kind>_<value-in-minor-units>_<size>.png (size = side for coins, width for notes)",
        "currencies": [dict(iso=k, caveat=CAVEATS.get(k), **v) for k, v in CURRENCIES.items()],
        "files": manifest_files,
        "skipped": SKIPPED,
    }
    with open(os.path.join(HERE, "manifest.json"), "w", encoding="utf-8") as f:
        json.dump(manifest, f, indent=2, ensure_ascii=False)
        f.write("\n")
    print(f"\n{len(manifest_files)} files written, {len(failures)} failures, {len(SKIPPED)} denominations skipped")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
