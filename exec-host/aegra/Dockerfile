# Aegra 範本映像：釘版本的 aegra-api 與相依（requirements.lock 帶 hash）＋啟動前檢查。
# 項目的圖要額外套件時，另寫一個 FROM 這個映像的 Dockerfile，見 README「圖要額外套件」。
FROM python:3.12.16-slim-bookworm

ENV PYTHONUNBUFFERED=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PIP_NO_CACHE_DIR=1

COPY requirements.lock /opt/exec-host/requirements.lock
RUN pip install --require-hashes --no-deps -r /opt/exec-host/requirements.lock \
    && addgroup --system app && adduser --system --ingroup app app

COPY preflight.py entrypoint.sh /opt/exec-host/

USER app
WORKDIR /app
EXPOSE 2026
ENTRYPOINT ["/opt/exec-host/entrypoint.sh"]
