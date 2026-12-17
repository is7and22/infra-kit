# Celery worker 範本映像：釘版本的 celery 與 OTel 套件（requirements.lock 帶 hash）＋啟動包裝。
# 項目的工作程式與相依另寫 FROM 這個映像的 Dockerfile 加進去，見 README「項目要填什麼」。
FROM python:3.12.16-slim-bookworm

ENV PYTHONUNBUFFERED=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PIP_NO_CACHE_DIR=1

COPY requirements.lock /opt/exec-host/requirements.lock
RUN pip install --require-hashes --no-deps -r /opt/exec-host/requirements.lock \
    && addgroup --system app && adduser --system --ingroup app app

COPY entrypoint.sh /opt/exec-host/

USER app
WORKDIR /app
ENTRYPOINT ["/opt/exec-host/entrypoint.sh"]
