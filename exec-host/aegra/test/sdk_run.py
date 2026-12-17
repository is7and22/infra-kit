"""用 LangGraph SDK 對範本起的 Aegra 跑一次 run，確認收到串流結束事件。

在 Aegra 映像裡執行（映像帶 langgraph_sdk）。結束碼：0 通過；1 不合。
"""

import asyncio
import os
import sys

import httpx
from langgraph_sdk import get_client

URL = os.environ["AEGRA_URL"]
TOKEN = os.environ["EXAMPLE_API_TOKEN"]


async def main() -> int:
    # 沒帶憑證要被擋：確認驗證真的生效，不是無驗證啟動
    async with httpx.AsyncClient() as http:
        anon = await http.post(f"{URL}/threads", json={})
    if anon.status_code != 401:
        print(f"FAIL 沒帶憑證建 thread 應得 401，得到 {anon.status_code}", file=sys.stderr)
        return 1

    client = get_client(url=URL, headers={"Authorization": f"Bearer {TOKEN}"})
    thread = await client.threads.create()
    events = []
    values = None
    async for part in client.runs.stream(thread["thread_id"], "echo", input={"text": "hi"}, stream_mode="values"):
        events.append(part.event)
        if part.event == "values":
            values = part.data
    print(f"events={events}", file=sys.stderr)
    if not events or events[-1] != "end":
        print("FAIL 沒收到串流結束事件 end", file=sys.stderr)
        return 1
    if not values or values.get("reply") != "echo: hi":
        print(f"FAIL 圖的輸出不對：{values}", file=sys.stderr)
        return 1
    print("OK run 串流到 end，輸出正確", file=sys.stderr)
    return 0


sys.exit(asyncio.run(main()))
