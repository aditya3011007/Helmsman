# Helmsman AI Service — FastAPI provider-failover engine (Sprint 8).
#
# Self-contained build context (services/ai-service/) — unlike the gateway,
# this service has no workspace dependency, so the context is the service dir
# itself (docker-compose sets `context: ./services/ai-service`).
#
# S08-05 will insert a sentence-transformers model pre-warm step
# (`RUN python -c "...SentenceTransformer(...)"`) before the final CMD so the
# ~80MB all-MiniLM-L6-v2 model is baked into the image and /ai/embed cold-starts
# in <500ms instead of downloading on first request.

FROM python:3.11-slim AS runtime
WORKDIR /app

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

# Runtime deps only — dev/test tooling (requirements-dev.txt) stays out of the
# image. Copying requirements first keeps the pip layer cached across app edits.
COPY requirements.txt ./
RUN pip install -r requirements.txt

COPY app ./app

EXPOSE 4200

# Healthcheck via the stdlib (slim image already ships Python) — no curl/wget
# apt layer needed. Exit 0 iff /health returns HTTP 200.
HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=5 \
  CMD ["python", "-c", "import sys, urllib.request; sys.exit(0 if urllib.request.urlopen('http://localhost:4200/health').getcode() == 200 else 1)"]

CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "4200"]
