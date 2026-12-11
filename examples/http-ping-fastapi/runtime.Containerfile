FROM docker.io/library/python:3.12-slim
COPY package/build/python_fastapi/requirements.txt /tmp/requirements.txt
RUN python -m pip install --no-cache-dir -r /tmp/requirements.txt
