# README translations

Keep all seven root READMEs in sync in the same commit whenever shared user-facing instructions change. Update English, Simplified Chinese, Traditional Chinese, Japanese, Korean, Spanish and Brazilian Portuguese. Check the download links, package names, commands and platform requirements in every language before pushing. Keep the shorter guides localized and link to the full technical reference for details.

# Release policy

- Before publishing, squash our own unpublished changes for the release into one commit. Do not rewrite published history to achieve this.
- Preserve other contributors' PR commits and authorship. Exclude merged PRs from the release squash.
- Keep a single rolling GitHub prerelease. Update `v0.1.0-beta` in place with `scripts/publish-beta.py` and verify the release and its assets after publishing.
