"""對兩組佇列各派幾個工作，確認只由對應那組 worker 執行。結束碼：0 通過；1 不合。"""

import os
import sys

from tasks import whoami

QUEUES = {
    os.environ["INTERACTIVE_QUEUE"]: os.environ["INTERACTIVE_WORKER"],
    os.environ["BATCH_QUEUE"]: os.environ["BATCH_WORKER"],
}
PER_QUEUE = 4

failed = False
sent = [(q, whoami.apply_async(args=[q], queue=q)) for q in QUEUES for _ in range(PER_QUEUE)]
for queue, result in sent:
    try:
        out = result.get(timeout=30)
    except Exception as e:  # 逾時 = 沒有 worker 吃這個佇列
        print(f"FAIL 佇列 {queue} 的工作沒被執行：{type(e).__name__}", file=sys.stderr)
        failed = True
        continue
    want = QUEUES[queue]
    ok = out["worker"].startswith(f"{want}@")
    print(f"{'OK  ' if ok else 'FAIL'} 佇列 {queue} → worker {out['worker']}（應為 {want}@...）", file=sys.stderr)
    failed |= not ok
sys.exit(1 if failed else 0)
