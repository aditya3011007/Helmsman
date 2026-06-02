"""Pytest session setup.

Disable the startup embeddings-warm so the FastAPI lifespan never tries to load
the real model during tests (it's covered by the importorskip test + the live
Docker smoke instead).
"""

import os

os.environ.setdefault("AI_SKIP_WARM", "1")
