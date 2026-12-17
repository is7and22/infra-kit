"""範例 Celery app：一個工作，回報是哪個 worker 執行的。項目換成自己的工作。

佇列由送出端決定（apply_async(queue=...) 或 task_routes），worker 端只決定吃哪些佇列。
"""

import os

from celery import Celery

app = Celery(
    "example",
    broker=os.environ["CELERY_BROKER_URL"],
    backend=os.environ.get("CELERY_RESULT_BACKEND"),
)
app.conf.update(
    task_acks_late=True,  # worker 中途掛掉時工作退回佇列，別台再拿
    task_reject_on_worker_lost=True,
    broker_connection_retry_on_startup=True,
)


@app.task(name="example.whoami", bind=True)
def whoami(self, label: str) -> dict:
    return {"label": label, "worker": self.request.hostname, "queue": self.request.delivery_info.get("routing_key")}
