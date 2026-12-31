# Benchmark

`bench` compares the servers listed in `lanes.json` through `POST /v2/render` only: how fast they are, and what they print.
Both lanes are this repository's server; only the browser differs.

| Lane | Browser |
|---|---|
| `chromium` | the pinned Chrome for Testing, the baseline |
| `zchromium` | zchromium |

The pinned build is the full Chrome and zchromium is a `headless_shell`, which is lighter by itself. A difference in speed is
that of the two packages, not of the paged media changes.

## Run

    make bench-quick    # smoke run, not a measurement
    make bench          # timing, quality and report; about an hour
    go run ./benchmark/bench run --aa && go run ./benchmark/bench report    # control run, about 40 minutes

Both images are built from this repository, the second with the zchromium build that `Dockerfile.zchromium` pins. To
compare another build, add `ZCHROMIUM=<archive>`, a `zchromium-VERSION-linux-x64.tar.gz` package.

The control run times the baseline against itself. More than one cell with a verdict means the harness is biased, and
`report` exits non-zero.

Before each block `run` waits up to 5 minutes for the load to fall to `-max-load` again, and records it. A lane with a
block that started above the limit gets no verdict. The same limit bounds the CPUs that other
processes keep busy during each cell (the host's CPU time, less the measured container's and the load generator's):
a cell above it gets no verdict. An A/A run is inconclusive, and fails, unless every cell could get a verdict: no load, no failed request and at least
4 blocks.

Results go to `results/<timestamp>/`: `report.html` (self-contained), `report.md`, `quality.json` and the raw
`meta.json`, `requests.jsonl`, `cells.jsonl`, `blocks.jsonl`.

`run` refuses a host with fewer than 10 CPUs (`-min-cpus`), a load average above 2 (`-max-load`), or load generator
CPUs that share a core with the servers' (`-cpuset`, `-load-cpus`; `-load-cpus=` turns pinning off). `-cpus`,
`-memory`, `-shm-size` and `-concurrency` set the server limits. Every value used is written into the results.

## Corpus

`corpus/<case>/` holds the sources and `case.json` (request fields and assertions, written from the CSS
specifications). `bench corpus` builds the `.zpt` files; the same sources give the same bytes.

The CSS paged media cases:

- `css-page-*`, `css-size-*`, `css-margin-boxes`, `css-running-content`, `css-references`, `css-footnote*`, `css-breaks`,
  `css-vertical` and `css-print-marks` test one topic each: what zchromium adds, what paged.js provides, and parts of the
  specifications that neither has. They send `css_page_size`.
- `css-paged` has many of these features in one document, and `book-long` is a book of about 100 pages. Both are timed.
- A `-pagedjs` case prints the document of its `source` with the paged.js polyfill, on the `chromium` lane only
  (`lanes`): zchromium is compared through its own CSS support.

Third-party files:

- `corpus/fonts/`: Liberation Sans and Serif, and subsets of Noto Sans CJK SC and Noto Color Emoji cut to the
  characters of `cjk-emoji` with `pyftsubset`; licences beside them.
- `corpus/toc-pagedjs/paged.polyfill.js`: `dist/paged.polyfill.js` of npm `pagedjs` 0.4.3 (MIT), SHA-256
  `f59f361802416c770d549a647958649af2cf6601999924bc00e4f507dad5269f`.
