"""HTTP routers for the AI service.

The ``ai`` router (S08-04) mounts ``POST /ai/{summarize,classify,extract,generate}``
over the failover router, plus ``POST /ai/embed`` (S08-05) over the local
embeddings provider. Mounted onto the FastAPI app in ``app.main``.
"""
