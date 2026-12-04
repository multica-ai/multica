"""Compatibility entry point for the standalone Apple Silicon packager."""
from pathlib import Path
import runpy

runpy.run_path(str(Path(__file__).resolve().parents[1] / "apps/macos-local/build.py"), run_name="__main__")
