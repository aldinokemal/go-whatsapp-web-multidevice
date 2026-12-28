See the [GOWA contribution guidelines](https://gowaoss.dev/contributing/).

## GitHub Actions

`.github/workflows/actions.lock` records the commit of every action the workflows use, and a job whose `uses:` line has no entry there fails. After adding or changing a `uses:` line, [regenerate the lockfile](https://docs.github.com/en/actions/how-tos/secure-your-work/lock-workflow-dependencies) with the GitHub CLI extension (`gh extension install github/gh-actions-lock` once), by running `gh actions-lock --no-narrow` at the repository root, and commit it with the change.
