# Third-Party Notices

Copyright (C) 2026 Varrovox contributors.

Varrovox is licensed under the **GNU Affero General Public License v3.0** (`AGPL-3.0-only`). See [LICENSE](LICENSE).

Varrovox builds on, embeds, and optionally downloads the following open-source projects, models, and third-party components.

---

## 1. Go Modules Compiled into `varrovox-server` and `vv` (`server/go.mod`)

### Direct Modules
- **`modernc.org/sqlite`** — BSD-3-Clause — Copyright (c) 2017 The Sqlite Authors. Includes transpiled **SQLite** (Public Domain, dedicated by Hwaci / SQLite authors).
- **`github.com/BurntSushi/toml`** — MIT — Copyright (c) 2013 TOML authors.
- **`github.com/google/uuid`** — BSD-3-Clause — Copyright (c) 2009, 2014 Google Inc.
- **`github.com/mattn/go-isatty`** — MIT — Copyright (c) Yasuhiro MATSUMOTO.
- **`golang.org/x/crypto`** — BSD-3-Clause — Copyright 2009 The Go Authors.
- **`golang.org/x/sys`** — BSD-3-Clause — Copyright 2009 The Go Authors.
- **`golang.org/x/term`** — BSD-3-Clause — Copyright 2009 The Go Authors.

### Compiled Indirect Modules & Transpiled C Components
- **`modernc.org/libc`** — BSD-3-Clause — Copyright (c) 2017 The Libc Authors. Includes code from **Go** (BSD-3-Clause, Copyright (c) 2009 The Go Authors), **musl libc** (MIT, Copyright © 2005–2020 Rich Felker et al.), **go-netdb** (MIT, Copyright (c) 2012 Dominik Honnef), and **NixOS/nixpkgs** (MIT, Copyright (c) 2003–2025 Eelco Dolstra and the Nixpkgs/NixOS contributors).
- **`modernc.org/mathutil`** — BSD-3-Clause — Copyright (c) 2014 The mathutil Authors.
- **`modernc.org/memory`** — BSD-3-Clause — Copyright (c) 2017 The Memory Authors. Includes **Go** (BSD-3-Clause, Copyright (c) 2009 The Go Authors) and **mmap-go** (BSD-3-Clause, Copyright (c) 2011 Evan Shaw).
- **`github.com/dustin/go-humanize`** — MIT — Copyright (c) 2005–2008 Dustin Sallings.
- **`github.com/ncruces/go-strftime`** — MIT — Copyright (c) 2022 Nuno Cruces.
- **`github.com/remyoudompheng/bigfft`** — BSD-3-Clause — Copyright (c) 2012 The Go Authors.

---

## 2. Frontend Packages Bundled in the Embedded Web UI (`web/package.json`)

The compiled Svelte SPA embedded in `varrovox-server` bundles the following libraries (whose inline license comments are stripped during minification):

- **`svelte`** — MIT — Copyright (c) 2016–2026 Svelte Contributors.
- **`clsx`** *(bundled via `svelte` runtime)* — MIT — Copyright (c) Luke Edwards.
- **`foliate-js`** — MIT — Copyright (c) 2022 John Factotum.
- **`@zip.js/zip.js`** *(vendored via `foliate-js`)* — BSD-3-Clause — Copyright (c) 2023 Gildas Lormeau.
- **`fflate`** *(vendored via `foliate-js`)* — MIT — Copyright (c) 2023 Arjun Barrett.
- **`construct-style-sheets-polyfill`** *(imported via `foliate-js`)* — MIT — Copyright 2019 Caleb Williams.

---

## 3. Python Pipeline (`pyproject.toml` / `uv.lock`) & Container Runtime Packages

- **`kokoro`, `misaki`** — Apache-2.0
- **`transformers`, `huggingface-hub`** — Apache-2.0
- **`requests`** — Apache-2.0 — Required `NOTICE` attribution: *Requests, Copyright 2019 Kenneth Reitz*.
- **`PyTorch`** — `Apache-2.0 AND Apache-2.0 WITH LLVM-exception AND BSD-2-Clause AND BSD-3-Clause AND BSL-1.0 AND ISC AND MIT AND Zlib` (bundles LLVM OpenMP, oneDNN, XNNPACK, protobuf, and related components).
- **`spacy`** — MIT
- **`en_core_web_sm`** — MIT, incorporating **WordNet 3.0** (Princeton University; verbatim notice reproduced below).
- **`beautifulsoup4`, `python-docx`, `markdown-it-py`, `striprtf`, `pdfminer.six`, `numpy`** — MIT / BSD-3-Clause (`numpy` additionally includes 0BSD, Zlib, and CC0-1.0 components)
- **`lxml`** — BSD-3-Clause (binary wheels bundle `libxml2`/`libxslt`/`libexslt` under MIT, `zlib` under Zlib, and where applicable `libiconv` under LGPL-2.1).
- **`regex`** — Apache-2.0 AND CNRI-Python
- **`cryptography`** *(via `pdfminer.six`)* — Apache-2.0 OR BSD-3-Clause
- **`standard-imghdr`, `typing-extensions`** — PSF-2.0
- **`uv`** *(in `local-worker` container)* — Apache-2.0 OR MIT
- **`setuptools`** — MIT; includes `setuptools.schema.json` and `distutils.schema.json` from **`validate-pyproject`** (`https://github.com/abravalheri/validate-pyproject`) under **MPL-2.0**, and **`fastjsonschema`** (Copyright (c) 2018 Michal Horejsek) under **BSD-3-Clause**.
- **`Pillow`** — MIT-CMU
- **`pypdfium2`** — Apache-2.0 / BSD-3-Clause (bundles prebuilt **PDFium** native libraries under BSD-3-Clause, Apache-2.0, MIT, IJG, FreeType, OpenJPEG, LCMS2, zlib, libpng, and libtiff; documentation CC-BY-4.0).
- **`soundfile`** — BSD-3-Clause (bundles **`libsndfile`** LGPL-2.1-or-later, **`libmp3lame`** LGPL-2.0-or-later, **`libmpg123`** LGPL-2.1-or-later, and **`libFLAC` / `libogg` / `libvorbis` / `libopus`** BSD-3-Clause).
- **`certifi`** — MPL-2.0 (`https://github.com/certifi/python-certifi`)
- **`tqdm`** — MPL-2.0 and MIT (`https://github.com/tqdm/tqdm`)
- **`mobi`** — GPL-3.0-only (compatible with AGPL-3.0-only under §13; `https://github.com/iscc/mobi`)
- **`phonemizer-fork`** — GPL-3.0-or-later (compatible with AGPL-3.0-only under §13; `https://github.com/bootphon/phonemizer`)
- **`espeakng-loader`** — MIT Python wrapper bundling compiled **`libespeak-ng`** under GPL-3.0-or-later (`https://github.com/thewh1teagle/espeakng-loader`, upstream C source at `https://github.com/espeak-ng/espeak-ng`)
- **`espeak-ng`** (system package in `local-worker` container) — GPL-3.0-or-later (`https://github.com/espeak-ng/espeak-ng`)
- **`num2words`** — LGPL-2.1-or-later (`https://github.com/savoirfairelinux/num2words`)
- **`FFmpeg`** (external CLI binary in container images) — GPL-3.0-or-later (Debian `local-worker` build) / GPL-2.0-or-later & LGPL-2.1-or-later (Alpine `server-only` build) (`https://ffmpeg.org`)
- **Container base OS packages (`alpine:3.25` / `python:3.12-slim` Debian):** Standard unmodified base OS packages (including `busybox` GPL-2.0-only in Alpine and GNU/Debian runtime packages).
- **Optional Apple Silicon local backend (not bundled in containers):** `mlx` / `mlx-metal` (MIT) and `mlx-audio` (MIT; pulls in `miniaudio` MIT, `sounddevice` MIT/PortAudio, `scipy` BSD-3-Clause, and `sentencepiece` Apache-2.0).

### Corresponding Source Availability & Written Offer (Published Container Images)

Published GHCR container images (`ghcr.io/varrovox/varrovox:latest` and `:lean`) distribute unmodified upstream Debian, Alpine, and PyPI binaries covered by GPL, LGPL, or MPL licenses (including `ffmpeg`, `busybox`, `espeak-ng`, `espeakng-loader`/`libespeak-ng`, `phonemizer-fork`, `mobi`, `num2words`, `soundfile`/`libsndfile`/`libmp3lame`/`libmpg123`, `setuptools`/`validate-pyproject`, `certifi`, and `tqdm`). Complete Corresponding Source for Varrovox (`GPLv3 §6(d) / AGPLv3 §6(d)`) is available at `https://github.com/varrovox/varrovox`. Upstream source packages for exact pinned Python versions in `uv.lock` and OS packages in `Dockerfile` are available from PyPI (`https://pypi.org`), Debian Snapshot (`https://snapshot.debian.org`), Alpine Linux (`https://git.alpinelinux.org/aports`), and the upstream repositories listed above.

**Written offer (`GPLv2 §3(b) / LGPLv2.1 §6(b)`):** For at least three (3) years from the date you receive any published Varrovox release container image, Varrovox will provide a complete machine-readable copy of the corresponding source code for any GPL/LGPL/MPL binary shipped in that image, for no more than the cost of physically performing source distribution (or at no charge via digital transfer), upon request via the **License / Corresponding Source Request** issue template at `https://github.com/varrovox/varrovox/issues/new/choose`.

Full upstream license texts and `NOTICE` files for Python and OS packages shipped inside the published Docker images are also retained in-image under `/app/.venv/lib/python3.12/site-packages/*.dist-info/` and `/usr/share/doc/`, alongside SPDX SBOM attestations attached to each GHCR release image.

---

## 4. Models & External Data Sources (Downloaded on Demand at Runtime)

These artifacts are **not** bundled in the repository or container images; they are downloaded on demand when their respective features are used:

- **Kokoro-82M** (`hexgrad/Kokoro-82M`) — Apache-2.0
- **wav2vec2-base-960h** (`facebook/wav2vec2-base-960h`) — Apache-2.0
- **ModernBERT Zero-Shot NLI** (`MoritzLaurer/ModernBERT-base-zeroshot-v2.0`) — Apache-2.0
- **CharsiuG2P** (`charsiu/g2p_multilingual_byT5_tiny_16_layers_100`, by Jian Zhu, Cong Zhang, and David Jurgens) — **CC BY 4.0** (`https://creativecommons.org/licenses/by/4.0/`)
- **WikiPron** (`CUNY-CL/wikipron`) & **ipa-dict** (`open-dict-data/ipa-dict`) — Apache-2.0 / MIT (pronunciation entries derived from Wiktionary under CC BY-SA)
- **Wikipedia & Wiktionary** — CC BY-SA 4.0
- **Project Gutenberg** & **Open Library** — Public domain books / CC0 metadata
- **Optional metadata/cover lookups:** On-demand metadata search and enrichment may also query **Audible** (`api.audible.com`), **Audnex** (`api.audnex.us`), and **Apple Books / iTunes** (`itunes.apple.com`). Externally fetched metadata and cover images remain subject to their respective providers' terms and copyrights.

---

## 5. Build-Locally Intel Arc GPU Variant (`Dockerfile` Target `local-worker-xpu`)

The `local-worker-xpu` target in `Dockerfile` is provided for **local builds only** and is **not** published as a prebuilt image on GHCR. Building it locally installs PyTorch XPU wheels from `https://download.pytorch.org/whl/xpu`, which include Intel runtime libraries (such as `intel-cmplr-lib-rt`, `intel-openmp`, and `onemkl-sycl-blas`) distributed under the **Intel Simplified Software License (ISSL)** alongside Ubuntu 24.04 Intel Level Zero packages. Those third-party Intel runtime components remain subject to Intel's license terms rather than `AGPL-3.0-only`.

---

## 6. Reproduced License Texts & Notices

### MIT License (applies to MIT-licensed components listed above)

```text
Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### BSD 3-Clause License (applies to BSD-3-Clause components listed above)

```text
Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.
3. Neither the name of the copyright holder nor the names of its contributors
   may be used to endorse or promote products derived from this software
   without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

### WordNet 3.0 License (bundled in `en_core_web_sm`)

```text
WordNet Release 3.0

This software and database is being provided to you, the LICENSEE, by
Princeton University under the following license.  By obtaining, using
and/or copying this software and database, you agree that you have
read, understood, and will comply with these terms and conditions.:

Permission to use, copy, modify and distribute this software and
database and its documentation for any purpose and without fee or
royalty is hereby granted, provided that you agree to comply with
the following copyright notice and statements, including the disclaimer,
and that the same appear on ALL copies of the software, database and
documentation, including modifications that you make for internal
use or for distribution.

WordNet 3.0 Copyright 2006 by Princeton University.  All rights reserved.

THIS SOFTWARE AND DATABASE IS PROVIDED "AS IS" AND PRINCETON
UNIVERSITY MAKES NO REPRESENTATIONS OR WARRANTIES, EXPRESS OR
IMPLIED.  BY WAY OF EXAMPLE, BUT NOT LIMITATION, PRINCETON
UNIVERSITY MAKES NO REPRESENTATIONS OR WARRANTIES OF MERCHANT-
ABILITY OR FITNESS FOR ANY PARTICULAR PURPOSE OR THAT THE USE
OF THE LICENSED SOFTWARE, DATABASE OR DOCUMENTATION WILL NOT
INFRINGE ANY THIRD PARTY PATENTS, COPYRIGHTS, TRADEMARKS OR
OTHER RIGHTS.

The name of Princeton University or Princeton may not be used in
advertising or publicity pertaining to distribution of the software
and/or database.  Title to copyright in this software, database and
any associated documentation shall at all times remain with
Princeton University and LICENSEE agrees to preserve same.
```
