"""Sphinx configuration for the Pointforge user and contributor guides."""

project = "Pointforge"
author = "Pointforge contributors"
language = "en"

extensions = ["myst_parser"]
myst_heading_anchors = 3
root_doc = "index"
exclude_patterns = ["_build"]
nitpicky = True

html_theme = "sphinx_rtd_theme"
