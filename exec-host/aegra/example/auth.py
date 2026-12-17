"""範例驗證：比對 Authorization: Bearer <EXAMPLE_API_TOKEN>。只示範形狀，項目換成自己的驗證。

Aegra 0.14.0 呼叫 @auth.authenticate 時只傳一個位置參數：請求標頭的 dict（鍵為小寫）。
不像 LangGraph Platform 依參數名注入 authorization、headers 等，所以參數只寫一個。
"""

import hmac
import os

from langgraph_sdk import Auth

auth = Auth()


@auth.authenticate
async def authenticate(headers: dict) -> Auth.types.MinimalUserDict:
    expected = os.environ.get("EXAMPLE_API_TOKEN", "")
    scheme, _, token = (headers.get("authorization") or "").partition(" ")
    if not expected or scheme.lower() != "bearer" or not hmac.compare_digest(token, expected):
        raise Auth.exceptions.HTTPException(status_code=401, detail="unauthorized")
    return {"identity": "example-user"}
