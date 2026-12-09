"""离线串行队列：同一时间只执行一个任务，idle 反映是否有任务在排队或执行。"""
from __future__ import annotations

import asyncio

import pytest

from ark_sidecar.core.queues import OfflineQueue, QueueStopped


async def test_runs_one_task_at_a_time() -> None:
    queue = OfflineQueue()
    running = 0
    most = 0
    order: list[str] = []

    async def handler(item):
        nonlocal running, most
        running += 1
        most = max(most, running)
        order.append(f"start {item}")
        await asyncio.sleep(0.01)
        order.append(f"end {item}")
        running -= 1
        return str(item)

    await queue.start(handler)
    try:
        assert queue.idle
        results = await asyncio.gather(*(queue.submit(i) for i in range(4)))
        assert results == ["0", "1", "2", "3"]  # 类型变了，顺序不变
    finally:
        await queue.stop()
    assert most == 1
    assert order[:2] == ["start 0", "end 0"]
    assert queue.idle


async def test_stop_finishes_running_task_and_fails_queued_ones() -> None:
    queue = OfflineQueue()
    started = asyncio.Event()

    async def handler(item):
        started.set()
        await asyncio.sleep(0.01)
        return item

    await queue.start(handler)
    running = asyncio.create_task(queue.submit("running"))
    await started.wait()
    assert not queue.idle
    queued = asyncio.create_task(queue.submit("queued"))
    await asyncio.sleep(0)
    await queue.stop()
    assert await running == "running"
    with pytest.raises(QueueStopped):
        await queued
    with pytest.raises(QueueStopped):
        await queue.submit("late")


async def test_failure_reaches_only_that_task() -> None:
    queue = OfflineQueue()

    async def handler(item):
        if item == "bad":
            raise ValueError("boom")
        return item

    await queue.start(handler)
    try:
        with pytest.raises(ValueError, match="boom"):
            await queue.submit("bad")
        assert await queue.submit("good") == "good"
    finally:
        await queue.stop()
