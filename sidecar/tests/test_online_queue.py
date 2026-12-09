"""在线队列：查询优先于建库写入，结果与异常如实返回，停止时不丢任务。"""
from __future__ import annotations

import asyncio

import pytest

from ark_sidecar.core.queues import OnlineQueue, QueueStopped


@pytest.fixture
def queue() -> OnlineQueue:
    return OnlineQueue()


async def test_returns_handler_result(queue: OnlineQueue) -> None:
    async def handler(item):
        return [t.upper() for t in item]

    await queue.start(handler)
    try:
        assert await queue.submit(["a"], OnlineQueue.QUERY) == ["A"]
    finally:
        await queue.stop()


async def test_query_jumps_ahead_of_indexed_work(queue: OnlineQueue) -> None:
    """建库写入排在前面时，后到的查询仍然先完成。"""
    order: list[str] = []
    release = asyncio.Event()

    async def handler(item):
        order.append(item)
        if item.startswith("index"):
            await release.wait()
        return item

    await queue.start(handler)
    try:
        first = asyncio.create_task(queue.submit("index-1", OnlineQueue.INDEX))
        await asyncio.sleep(0)  # 让 worker 先取走第一个建库任务
        later = [asyncio.create_task(queue.submit(f"index-{i}", OnlineQueue.INDEX)) for i in (2, 3)]
        await asyncio.sleep(0)
        query = asyncio.create_task(queue.submit("query", OnlineQueue.QUERY))
        await asyncio.sleep(0)
        assert queue.pending == 3
        release.set()
        assert await query == "query"
        await asyncio.gather(first, *later)
    finally:
        await queue.stop()
    assert order == ["index-1", "query", "index-2", "index-3"]


async def test_handler_failure_reaches_only_that_job(queue: OnlineQueue) -> None:
    async def handler(item):
        if item == "bad":
            raise ValueError("boom")
        return "ok"

    await queue.start(handler)
    try:
        with pytest.raises(ValueError, match="boom"):
            await queue.submit("bad", OnlineQueue.QUERY)
        assert await queue.submit("good", OnlineQueue.QUERY) == "ok"
    finally:
        await queue.stop()


async def test_stop_finishes_running_job_and_fails_queued_ones(queue: OnlineQueue) -> None:
    started = asyncio.Event()

    async def handler(item):
        started.set()
        await asyncio.sleep(0.01)
        return item

    await queue.start(handler)
    running = asyncio.create_task(queue.submit("running", OnlineQueue.INDEX))
    await started.wait()
    queued = asyncio.create_task(queue.submit("queued", OnlineQueue.QUERY))
    await asyncio.sleep(0)
    await queue.stop()
    assert await running == "running"
    with pytest.raises(QueueStopped):
        await queued
    with pytest.raises(QueueStopped):
        await queue.submit("late", OnlineQueue.QUERY)


async def test_rejects_unknown_priority(queue: OnlineQueue) -> None:
    await queue.start(lambda item: item)
    try:
        with pytest.raises(ValueError):
            await queue.submit("x", "urgent")
    finally:
        await queue.stop()
