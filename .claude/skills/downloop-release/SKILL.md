---
name: downloop-release
description: Publish a new Downloop version on GitHub with installers for every system. Use only when the user asks to release or publish a version.
---

# Release Downloop

Publishing is public and hard to take back. Confirm the version number with the user before pushing the tag.

1. Check that the work is committed, on the main branch and pushed, and that the **Tests** workflow passed for it.
   After Dependabot updates run `scripts/notices.sh` first, so that `THIRD_PARTY.txt` names the right versions.
2. Pick the version: fixes raise the last number, features the middle one. `-beta.1` at the end makes a pre-release.
   If `extension` changed, raise `version` in its `manifest.json` too and commit that.
3. After the user agrees: `git tag v1.2.3 && git push origin v1.2.3`
4. Follow it with `gh run watch`. The **Installers** workflow tests, packages, installs each package once and publishes.
   Linux and Windows are published first; the Mac's jobs run apart and add the `.dmg` when a Mac was free.
5. Check `gh release view v1.2.3`: 6 Linux files, 4 Windows, 1 Mac, the extension and `SHA256SUMS`.

If a Linux or Windows job fails, nothing is published. If only a Mac job fails, the release is out without the `.dmg`:
use **Re-run failed jobs** when the cause was GitHub's. Otherwise fix it and use a new version number; do not move a tag that others may have seen.
