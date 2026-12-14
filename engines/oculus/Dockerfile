# Engine image for danibor/oculus-v2.0-multilingual (see server.py). Weights are mounted, not baked in.
# Build and push: engines/oculus/build.sh
FROM python:3.12.8-slim-bookworm

RUN pip install --no-cache-dir torch==2.5.1 transformers==4.46.3 safetensors==0.4.5 tokenizers==0.20.3

COPY server.py /app/server.py
ENV OCULUS_WEIGHTS=/models/oculus OCULUS_SERVED=oculus OCULUS_PORT=8000 PYTHONUNBUFFERED=1
EXPOSE 8000
ENTRYPOINT ["python", "/app/server.py"]
