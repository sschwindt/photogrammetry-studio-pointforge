# Publish on Read the Docs Community

## Prepare the GitHub repository

Use the contents of `photogrammetry-studio/` as the root of a public GitHub repository. The repository should contain `.readthedocs.yaml`, `.gitignore`, `README.md`, `LICENSE`, `go.mod`, and the `docs/`, `web/`, and `tools/` directories alongside the Go source files. Keep the parent workspace, Metashape files, specimen data, and reconstruction outputs local. Review the staged file list with `git diff --cached --name-only` before committing and pushing the default branch.

## Preview the documentation locally

Run these commands from the Pointforge source directory with Python 3.12. Python here is a documentation build dependency. The packaged application runs without it.

### Linux and macOS

```sh
python3.12 -m venv .venv-docs
.venv-docs/bin/python -m pip install -r docs/requirements.txt
.venv-docs/bin/python -m sphinx -W -b html docs docs/_build/html
```

### Windows PowerShell

```powershell
py -3.12 -m venv .venv-docs
.\.venv-docs\Scripts\python.exe -m pip install -r docs/requirements.txt
.\.venv-docs\Scripts\python.exe -m sphinx -W -b html docs docs/_build/html
```

Open `docs/_build/html/index.html`. The user guides include sections from `README.md` so updates also reach the README shipped with Pointforge packages.

## Import into Read the Docs

1. Sign in to [Read the Docs Community](https://app.readthedocs.org/) with GitHub.
2. Install the [Read the Docs Community GitHub App](https://github.com/apps/read-the-docs-community/installations/new/) and grant it access to the Pointforge repository.
3. In the Read the Docs dashboard, choose **Add project**, select the repository, and finish the import. Read the Docs will pick up `.readthedocs.yaml` from the default branch.
4. Open **Builds** and select the first build. After it succeeds, use **View docs** to get the hosted documentation URL. Later pushes build through the GitHub integration. [Read the Docs tutorial](https://docs.readthedocs.com/platform/stable/tutorial/)
