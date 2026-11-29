# Embedded runways

The runways of the world's large and medium airports, compiled into the uScope
binary so the scope can draw each one to scale where it lies, on a handheld
with no network.

| File | Size | Holds | Read with |
|---|---|---|---|
| `runways.bin.gz` | 87,457 bytes | 5,998 runways at 4,408 airports | `Set.Within` |

`runways.Load()` decodes it once and hands back one `*Set`.

## Where it came from

[OurAirports](https://ourairports.com), from the CSV files its maintainer
publishes on GitHub Pages:

| File | What is taken from it |
|---|---|
| `https://davidmegginson.github.io/ourairports-data/airports.csv` | which airports are large or medium, and each one's ICAO and GPS code |
| `https://davidmegginson.github.io/ourairports-data/runways.csv` | the runways: both ends, both designators, surface, width, closed flag |

The repository behind those URLs,
[davidmegginson/ourairports-data](https://github.com/davidmegginson/ourairports-data),
is released under The Unlicense: "This is free and unencumbered software
released into the public domain." Nothing needs attributing, and the data is
credited here anyway.

One caveat about the sources of that statement. ourairports.com was serving an
expired TLS certificate on 29 November 2026, so the site's own page could not
be read that day, and the licence above rests on the repository and on what the
data's maintainer says there. Look at the site again before relying on it for
anything beyond what this repository does.

## What is kept

A runway is kept when every rule below holds. Each of them is a line in
`Build`, and each has a row in `testdata/runways.csv` that fails it.

- Its airport is `large_airport` or `medium_airport`. Small fields and
  heliports are most of the file and none of what an airliner on the scope is
  lining up with.
- `closed` is exactly `0`.
- All four end coordinates are finite numbers on the globe, and the two ends
  are different points.
- The two ends are no further apart than 0.1 degrees of latitude and 1.0 of
  longitude. No real runway is that long, and `Within` relies on the cap: it
  starts its walk 0.1 degrees south of the box and knows it has missed nothing.
  A runway past the cap is a typo in the source.
- Both designators, trimmed and upper-cased, are one to four letters or digits.
- The surface is hard. The text is upper-cased, cut on any of `-`, `/`, space
  and comma, and the first piece has to be one of
  `ASP ASPH ASPHALT BIT BITUM BITUMEN CON CONC CONCRETE PEM MAC TAR PAVED COM COP`.
  `PEM` is OurAirports' "partially concrete, asphalt or bitumen-bound
  macadam", and `COM` and `COP` are composites. So `ASPH-G`, `CONC/ASPH` and
  `Asphalt` pass, and `TURF`, `GRS`, `GRVL`, `DIRT`, `WATER`, `UNK` and a blank
  do not.

The width is kept when it is a whole number of feet from 1 to 500, and
becomes 0, meaning unknown, when it is blank, not a number or past that.

### Which airport a runway belongs to

A runway is filed under the airport's ICAO code, because that is the key the
scope's airport marks use: uAirwaves' `pkg/airports` reads the same
OurAirports file and keys it by ICAO, so the two line up without a lookup
table. The order is

1. `icao_code`, when it is exactly four letters;
2. else `gps_code`, when it is exactly four letters or digits;
3. else OurAirports' own `ident`, when it is one to eight letters, digits or
   hyphens;
4. else the runway is dropped.

### Order and rounding

Coordinates are rounded to the format's 1e-5 degree grid inside `Build`, so
what it returns is exactly what `Decode` returns after an `Encode`. The result
is sorted by airport, then both designators, then the four coordinates, and
exact duplicates are removed. The same two input files always give the same
bytes.

## The packed format

gzip over a body of varints. `pkg/runways/codec.go` carries the full layout in
a comment above the constants; the short version:

```
"URWY"          magic
version         uvarint
airport count   uvarint
per airport:
  ident         uvarint length (1 to 8), then bytes
  runway count  uvarint, at least 1
  per runway:
    low ident, high ident   uvarint length (1 to 4), then bytes
    width in feet           uvarint, 0 to 500
    low lat, low lon        zigzag varint, 1e-5 degrees, the step from the
                            previous runway's low end across the whole file
    high lat, high lon      zigzag varint, the step from this runway's low end
```

Coordinates are fixed point at about a metre, which is finer than a pixel at any
range the scope draws, and steps take two or three bytes where positions would
take five. The airport is written once for its runways instead of once each.
gzip at its best level does the rest.

`Decode` checks everything it reads. Counts are compared with the bytes that
are left before anything is allocated for them, the decompressed body is capped
at 8 MiB, the file at 100,000 runways and 50,000 airports, and every ident,
width and coordinate is validated, so a damaged or crafted file comes back as
one of the sentinel errors at the top of `codec.go` instead of a panic. `Encode`
applies the same rules and refuses to write a file `Decode` would refuse. Every
string in a decoded `Set` is a window on one copy of the body.

## Looking a box up

A `Set` is one slice sorted by each runway's southern end. `Within` finds the
first runway that could reach the box with a binary search and walks forward
until the southern ends pass the box's top. That is a latitude band of a few
hundred runways at most, each tested for longitude. A box that runs past 180 or
-180 also finds the runways on the far side of the dateline. Given a slice with
room, it allocates nothing.

## Regenerating

```
make runway-data
```

That runs `go run ./internal/tools/runwaygen -out pkg/runways/runways.bin.gz`,
which downloads the two CSVs, builds the runways and writes the file. The
generator talks only to `davidmegginson.github.io` over https, with a 64 MiB cap per file and a two
minute timeout. Redirects are held to the same host.

`-airports` and `-runways` together read two local copies instead and download
nothing. `-base` points the download elsewhere, for a mirror, and is still
checked against the host list.

The output is reproducible: the same two files give the same bytes, so a run
over unchanged data leaves `git status` clean. A new Go release can change the
compressor's output, so after a toolchain upgrade expect one run to differ
without the data having changed.

`go test -tags integration ./internal/tools/runwaygen/` downloads the two files
and checks the columns `Build` needs are still there. It is the test that
notices OurAirports renaming one.
