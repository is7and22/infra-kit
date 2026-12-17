"""範例圖：把輸入訊息原樣接一句回覆，不呼叫模型。項目換成自己的圖。"""

from typing import TypedDict

from langgraph.graph import END, START, StateGraph


class State(TypedDict, total=False):
    text: str
    reply: str


def echo(state: State) -> State:
    return {"reply": f"echo: {state.get('text', '')}"}


builder = StateGraph(State)
builder.add_node("echo", echo)
builder.add_edge(START, "echo")
builder.add_edge("echo", END)
graph = builder.compile()
