# Third-Party Notices

Varrovox is licensed under the **GNU Affero General Public License v3.0** (`AGPL-3.0-only`). See [LICENSE](LICENSE).

Varrovox builds on and optionally downloads the following open-source projects, models, and third-party runtimes:

## Bundled / Linked Software

- **Go standard & direct modules (`server/go.mod`):**
  - `modernc.org/sqlite` — BSD-3-Clause
  - `github.com/BurntSushi/toml` — MIT
  - `github.com/google/uuid` — BSD-3-Clause
  - `github.com/mattn/go-isatty` — MIT
  - `golang.org/x/sys` — BSD-3-Clause
- **Frontend (`web/package.json`):**
  - `Svelte 5` — MIT
  - `foliate-js` — MIT
- **Python pipeline (`pyproject.toml` / `uv.lock`) & container runtime packages:**
  - `kokoro`, `misaki` — Apache-2.0
  - `transformers`, `huggingface-hub` — Apache-2.0
  - `PyTorch` — BSD-3-Clause
  - `spacy` & `en_core_web_sm` — MIT
  - `beautifulsoup4`, `lxml`, `Pillow`, `python-docx`, `markdown-it-py`, `striprtf`, `pdfminer.six`, `pypdfium2`, `numpy`, `soundfile` — MIT / BSD / Apache-2.0 / HPND
  - `mobi` — GPL-3.0-only (compatible with AGPL-3.0-only under §13)
  - `phonemizer-fork`, `espeak-ng`, `espeakng-loader` — GPL-3.0-or-later (compatible with AGPL-3.0-only under §13)
  - `num2words`, `libsndfile` — LGPL-2.1-or-later
  - `FFmpeg` (runtime CLI binary in container images) — LGPL-2.1+ / GPL-2.0+

## Models & Data Sources (Downloaded on Demand at Runtime)

These artifacts are **not** bundled in the repository or container images; they are downloaded on demand when their respective features are used:

- **Kokoro-82M** (`hexgrad/Kokoro-82M`) — Apache-2.0
- **wav2vec2-base-960h** (`facebook/wav2vec2-base-960h`) — Apache-2.0
- **ModernBERT Zero-Shot NLI** (`MoritzLaurer/ModernBERT-base-zeroshot-v2.0`) — Apache-2.0
- **CharsiuG2P** (`charsiu/g2p_multilingual_byT5_tiny_16_layers_100`, by Jian Zhu, Cong Zhang, and David Jurgens) — **CC BY 4.0** (https://creativecommons.org/licenses/by/4.0/)
- **WikiPron** (`CUNY-CL/wikipron`) & **ipa-dict** (`open-dict-data/ipa-dict`) — Apache-2.0 / MIT (pronunciation entries derived from Wiktionary under CC BY-SA)
- **Wikipedia & Wiktionary** — CC BY-SA 4.0
- **Project Gutenberg** & **Open Library** — Public domain books / CC0 metadata

## Intel Arc GPU Container Variant (`local-worker-xpu` / `:xpu`)

The optional Intel Arc GPU Docker image (`Dockerfile` target `local-worker-xpu` / `ghcr.io/varrovox/varrovox:xpu`) installs PyTorch XPU wheels from `https://download.pytorch.org/whl/xpu`, which include Intel runtime libraries (such as `intel-cmplr-lib-rt`, `intel-openmp`, and `onemkl-sycl-blas`) distributed under the **Intel Simplified Software License** alongside Ubuntu 24.04 Intel Level Zero packages. Those third-party Intel runtime components remain subject to Intel's license terms rather than AGPL-3.0-only.
