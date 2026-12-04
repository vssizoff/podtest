FROM docker.io/library/python:3.12-slim
RUN python -m pip install --no-cache-dir fastapi==0.115.12 httpx==0.28.1
