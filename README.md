# rethymno-emergency-pharmacy

A local, CPU-only OCR pipeline that turns the weekly **Rethymno pharmacy duty
schedule** — published as a JPEG image on [fskriti.gr](https://fskriti.gr/εφημερίες-φαρμακείων-ρεθύμνου/) —
into validated, deterministic JSON. Written in Go, no database, no cloud by
default: the CLI, the library behind it, and an optional internal HTTP API are
the whole surface. An opt-in TypeSafe System One adjudicator can resolve
ambiguous catalog matches and flag implausible entries the catalog does not
contain — off unless asked for, warnings only, and never able to write a
pharmacy the catalog does not contain (see `--judge` below).

```
image → OpenCV preprocessing → PP-OCRv6 (ONNX Runtime) → layout → parse → validate → JSON
```

## What it does

- Downloads the current weekly schedule from the FSKriti WordPress gallery, or
  parses any local schedule image (`rethymno-emergency-pharmacy parse ./schedule.jpg`).
- Preprocesses the image with OpenCV (via GoCV): deskew, grid-line removal,
  column detection.
- OCRs the table with **PP-OCRv6** on **ONNX Runtime** (CPU only).
- Reconstructs the 4-column × 2-day table layout, derives day names from dates
  (Zeller's congruence — day names are unreliable for OCR, dates are not).
- Parses each day's two duty shifts (`08:00–21:00` and `21:00–08:00`) into
  pharmacy entries: name, address, phone, per-entry OCR confidence.
- Validates the result against the municipality's official pharmacy catalog
  (69 entries, one per shop, embedded in the binary) and emits warnings for unknown matches.
- **Enriches matched pharmacies** with the Google Places catalog block (place
  ID and Maps URL; for some entries also contact details, opening hours and
  base64 photo thumbnails) when the reference catalog carries it.
- Outputs deterministic JSON: stable key order, embedded image SHA-256 and
  per-stage timing.

The models (PP-OCRv6 detection + recognition) and the ONNX Runtime C library
are **embedded into the binary** — a `go build` produces a self-contained
artifact that needs only the OpenCV shared libraries at runtime.

### Why not a vision LLM?

In September 2026 we evaluated reading the schedule image with a
vision-capable LLM (DeepSeek V4.1 Flash) instead of the OCR pipeline. The
model read the image well and the approach is much simpler, but it cannot
canonicalize names against the reference catalog, verify phone numbers, or
guarantee deterministic output — so the validated pipeline stays. The full
comparison is in [VISION_EVALUATION.md](VISION_EVALUATION.md).

## Requirements

- Go 1.25+ with CGO enabled
- OpenCV 4.6 (`libopencv-dev`; gocv v0.31.0)
- ONNX Runtime 1.23.2 (CPU build)

> **Known platform quirk:** on hosts with glibc ≥ 2.39 the combination of the
> Go runtime, GoCV and OpenCV allocations is known to crash (SIGSEGV). The
> same binary runs fine on Debian bookworm (glibc 2.36) — use the Docker image
> for development unless you are on a compatible host. See
> [DEVELOPMENT_BLOG.md](DEVELOPMENT_BLOG.md) for the full story.

## Quick start (Docker, recommended)

```sh
docker build -t rethymno-emergency-pharmacy:dev .
docker run --rm -v "$PWD:/data" -w /data rethymno-emergency-pharmacy:dev \
  go run ./cmd/rethymno-emergency-pharmacy parse testdata/schedules/10.08.2026-17.08.2026_page-0001-2.jpg
```

or use the Makefile helper:

```sh
make demo-json
```

## Build from source

Download the ONNX Runtime library and the PP-OCRv6 models (pinned and
SHA-256 verified), then build with the model directory on disk:

```sh
./scripts/bootstrap.sh
export PHARMA_OCR_ORT_LIB=$PWD/third_party/onnxruntime-linux-x64-1.23.2/lib/libonnxruntime.so
go build -o rethymno-emergency-pharmacy ./cmd/rethymno-emergency-pharmacy
./rethymno-emergency-pharmacy parse --models models testdata/schedules/10.08.2026-17.08.2026_page-0001-2.jpg
```

Embedding happens automatically: `//go:embed` (see `assets_embed.go`) packs
the files from `models/` and `third_party/` into the binary, so a plain
`go build` after `bootstrap.sh` yields a binary that needs no model files at
runtime. Module consumers without the checked-in assets must build with
`-tags noembed_assets` and point `ClientConfig.ModelPath` at a models
directory.

## CLI

```
rethymno-emergency-pharmacy ingest                     download current FSKriti schedule, parse, print JSON
rethymno-emergency-pharmacy parse [flags] <image>      parse a local schedule image to JSON
rethymno-emergency-pharmacy inspect <image> [flags]    print preprocessing + OCR diagnostics
rethymno-emergency-pharmacy benchmark <dir> [flags]    run stage timings over images in <dir>
rethymno-emergency-pharmacy serve [flags]              internal HTTP API with a daily-refreshed cache
rethymno-emergency-pharmacy version                    print version

Flags:
  --models <dir>    ONNX model directory (default: embedded in the binary)
  --debug <dir>     write debugging artifacts under <dir>
  --source <url>    source URL recorded in the JSON
  --city <name>     city name recorded in the JSON (default: Ρέθυμνο)
  --iterations <n>  benchmark repetitions (default 1)
  --listen <addr>   serve: HTTP listen address (default 127.0.0.1:8080)
  --cache-ttl <d>   serve: cache TTL for parsed schedules (default 24h)
  --judge           ingest/parse/serve: adjudicate ambiguous catalog matches and
                    flag implausible unmatched entries with TypeSafe System One
                    (sends OCR text to api.typesafe.ai; requires
                    TYPESAFE_API_KEY; decisions are cached)
  --judge-model     pinned System One model (default jev-1.13.0)
  --judge-cache     judge decision cache file (default: user cache dir)
```

### Optional: TypeSafe System One adjudication

The catalog has one entry per shop, and today no two entries share a phone
number: a shop listed under two names carries the second one in `aliases`. If a
phone number does match several catalog entries, the similarity matcher
scores `max(name, address)`: an exact address match to one twin overrides the
other twin's name evidence, and with an identical address the tie-break decides
and the OCR name is never consulted — the
wrong pharmacy's name, coordinates and Google data can be filled silently.
With `--judge` (or
`ClientConfig.IdentityJudge`), TypeSafe System One reads the OCR name and
selects the one catalog entry it describes — or answers `none`. The measured
gate (TYPESAFE_EVALUATION.md §4.1) accepts a selection only at 0.8 confidence
and 0.8 same-pharmacy Noul; everything else keeps the deterministic pick and
adds a warning. Every decision is recorded in `--judge-cache` and reused, so
output stays deterministic; deleting the cache file (or one entry) forces
re-evaluation. In containers without `$HOME`, pass `--judge-cache` explicitly
(ideally into a mounted volume) so the decisions persist and stay reviewable.

The same flag also verifies entries the catalog cannot rescue — their phone
number matches nothing. One Noul per field asks "is this a plausible Greek
pharmacy name?" and "is this a plausible street address in or near Rethymno?";
`pipeline.VerifyPlausibility` turns probabilities below the measured gates
(address 0.7, name 0.5, TYPESAFE_EVALUATION.md §4.2) into additive warnings.
The judgment only reports: no name, address or score is ever rewritten, and
both judges share the one `--judge-cache`. With
`ClientConfig.PlausibilityJudge` the verifier can be enabled independently of
identity adjudication.

This is the one code path that leaves the machine: it is
opt-in, default off, and sends only OCR text of public pharmacy data. The
System One calls go through the community `jev-go` SDK
(`github.com/mheers/typesafeai-systemone-jev-go`); `internal/adjudicate` layers
the identity and plausibility judgments on top. Besides `TYPESAFE_API_KEY`, the
SDK honors `TYPESAFE_BASE_URL`, `TYPESAFE_DEFAULT_MODEL` and
`TYPESAFE_LOG_LEVEL`; an explicitly configured model (`--judge-model`,
`IdentityJudgeConfig.Model`) wins.

### HTTP API

`rethymno-emergency-pharmacy serve` exposes the schedule as an internal JSON API for
service-to-service use. It fetches the upstream schedule image **once a
day, at local midnight** (plus a startup warm-up) — the cache is never
trusted to be current across days, because the schedule can change
mid-week — and requests are served exclusively from the cache, so the OCR
pipeline runs at most once per day:

```sh
rethymno-emergency-pharmacy serve --listen 127.0.0.1:8080
curl -fsS localhost:8080/schedule/current | jq '.days'
curl -fsS "localhost:8080/schedule/week?date=15/08/2026" | jq '.days[0]'
```

Routes, cache semantics and the response contract are documented in
[INTEGRATION.md](INTEGRATION.md#4-http-api-serve).

### Example output

```sh
$ rethymno-emergency-pharmacy parse testdata/schedules/10.08.2026-17.08.2026_page-0001-2.jpg
```

```json
{
  "source_url": "",
  "city": "Ρέθυμνο",
  "days": [
    {
      "date": "10/08/2026",
      "day": "ΔΕΥΤΕΡΑ",
      "shifts": [
        {
          "from": "08:00",
          "to": "21:00",
          "pharmacies": [
            {
              "name": "ΠΑΠΑΤΖΑΝΗ ΜΑΡΙΑ",
              "address": "TEPAKAPH96 96GERAKARISTR",
              "phone": "2831023347",
              "confidence": 0.9
            }
          ]
        },
        {
          "from": "21:00",
          "to": "08:00",
          "pharmacies": [
            {
              "name": "ΔΑΦΝΟΜΗΛΗ ΓΕΩΡΓΙΑ",
              "address": "ΔHMOKPATIAΣ6",
              "phone": "2831056850",
              "confidence": 0.9
            }
          ]
        }
      ]
    }
  ]
}
```

## Use as a Go library

```go
package main

import (
	"context"
	"log"
	"os"

	rethymnoemergency "github.com/mheers/rethymno-emergency-pharmacy"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "ocr-worker" {
		os.Exit(rethymnoemergency.WorkerMain(os.Args[2:]))
	}
	client, err := rethymnoemergency.New(rethymnoemergency.ClientConfig{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	out, err := client.ParseJSON(context.Background(), "schedule.jpg", rethymnoemergency.Options{})
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout.Write(out)
}
```

OCR inference runs in a **worker subprocess** by default: the ONNX Runtime
library corrupts OpenCV allocations when loaded into the same process. The
host binary must expose an `ocr-worker` subcommand (see above), or set
`ClientConfig.WorkerCommand` / `ClientConfig.Backend = BackendInProcess`.

## Project layout

```
cmd/rethymno-emergency-pharmacy/     CLI (ingest, parse, inspect, benchmark, serve)
cmd/lookup-places/                   Google Places lookup of the reference catalog (proposal, review list, apply)
cmd/merge-golden/                    one-off merge of the Google-enriched golden catalog into the reference
internal/adjudicate/  TypeSafe System One judgments (jev-go SDK), decision cache
internal/server/      internal HTTP API: TTL cache, midnight refresh
internal/fetch/       HTTP download of the FSKriti schedule page
internal/extract/     schedule-image detection and week selection
internal/vision/      OpenCV preprocessing (deskew, grid removal, columns)
internal/ocr/         PP-OCRv6 on ONNX Runtime, worker subprocess
internal/layout/      table reconstruction and day derivation
internal/parse/       domain entry parsing
internal/validate/    reference catalog lookup and validation
testdata/schedules/   weekly schedule images
testdata/reference/   pharmacy catalog and duty-page fixtures
pharmacyocr.go        public library API
scripts/bootstrap.sh  pinned, SHA-verified model/ORT downloads
```

## Documentation

- [INTEGRATION.md](INTEGRATION.md) — how an external application can use and
  import this tooling: Go library, CLI, Docker, and a proposed internal HTTP
  API with a 24 h cache.
- [DEVELOPMENT_BLOG.md](DEVELOPMENT_BLOG.md) — a full developer story: Greek
  OCR chaos, the GoCV/glibc crash, the ORT heap corruption, the NCHW/HWC
  tensor-order bug, and how each was solved.
- [VISION_EVALUATION.md](VISION_EVALUATION.md) — why the validated OCR
  pipeline stays: the September 2026 comparison against a vision LLM and the
  decision to keep the deterministic implementation.
- [TYPESAFE_EVALUATION.md](TYPESAFE_EVALUATION.md) — where System One judgments
  can replace fragile parsing heuristics (catalog identity adjudication, line
  classification, golden-catalog merge, plausibility verification), the measured
  golden-merge adjudicator now used by `merge-golden`, the measured
  catalog-identity adjudicator wired into the runtime behind `--judge`, the
  measured plausibility verifier for unmatched entries (warnings-only, wired
  behind the same flag), and the guardrails they run behind.
- `rethymno-emergency-pharmacy inspect <image>` — geometry, columns and raw OCR diagnostics
  for a single image.

## Data sources

- Weekly schedule image: [fskriti.gr](https://fskriti.gr/εφημερίες-φαρμακείων-ρεθύμνου/)
- Structured duty page (cross-check): [rethymno.gr](https://www.rethymno.gr/information-services/pharmacies/pharmacies.html)
- Pharmacy catalog (validation dictionary): [rethymno.gr](https://www.rethymno.gr/guide/pharmacies)
- Google Places positions: looked up on demand with `cmd/lookup-places` (see
  below) and stored in the reference catalog. There is no scheduled refresh: a
  pharmacy that moves stays wrong until the lookup is run again.
- `cmd/merge-golden` did the August 2026 enrichment of 13 entries. The
  expat-map-guide workflow that produced its input was deleted on 2026-08-18.

### Shops with two names

A shop that the municipality lists under two names is one entry. The second name
goes into its optional `aliases` list, and a duty sheet that prints it resolves
to that entry, which is also the name shown:

```json
{ "name": "Τσιομπίκας Γρηγόριος", "aliases": ["Δαμβακεράκης"], "phone": "28310 54706" }
```

An alias that equals another name or alias in the catalog makes the catalog fail
to load.

### Correcting the catalog positions

The command is plain Go and needs neither OpenCV nor ONNX Runtime.

```sh
# 1. Look every entry up. The catalog is not touched.
#    GOOGLE_PLACES_API_KEY must be set in the environment; there is no flag for it.
go run ./cmd/lookup-places -out /tmp/lookup

# 2. Go through /tmp/lookup/review.md. For each entry that needs a decision, set
#    "approved_place_id" in /tmp/lookup/proposal.json to the confirmed candidate,
#    or leave it empty to keep the entry as it is.
#    Never approve one place for two entries: the guide refuses a catalog in
#    which a place ID occurs twice.

# 3. Write the accepted and approved places to both catalog copies.
go run ./cmd/lookup-places -apply /tmp/lookup/proposal.json
```

An entry costs one request (its phone number), or two when that finds no place
with the number and its name is searched as well. `-max-requests` caps the run
(default 150). A match is accepted only when exactly one place has the catalog
phone number, lies in the Rethymno region, is not permanently closed, is at most
1 km from the old position, and no other catalog entry has the same number.
Everything else goes to the review list, including an entry that already has a
place ID and that Google now lists elsewhere. Google's address is shown there as
a hint; the catalog keeps its own. Step 3 can be repeated as answers come in.

## License

MIT — see [LICENSE](LICENSE).
