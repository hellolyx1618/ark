"""双队列：在线高优先队列与离线串行队列。"""
from __future__ import annotations

import asyncio
import logging
from dataclasses import dataclass, field
from typing import Any, Awaitable, Callable

log = logging.getLogger(__name__)


@dataclass
class Job:
    """队列中的一个任务：任意内容，以及放回结果的 Future。"""

    item: Any
    future: asyncio.Future[Any] = field(default_factory=lambda: asyncio.get_running_loop().create_future())


class QueueStopped(RuntimeError):
    """任务提交时队列已经停止。"""


class _Worker:
    """串行 worker 的公共部分：同一时间只执行一个任务。

    - 按顺序检查各个队列，从第一个非空的队列里取任务；
    - 停止后不再开始新任务，仍在排队的任务以 QueueStopped 结束；
    - 单个任务失败只影响它自己，不会带走 worker。
    """

    def __init__(self, queues: tuple[asyncio.Queue[Job], ...]) -> None:
        self._queues = queues
        self._worker: asyncio.Task[None] | None = None
        self._handler: Callable[[Any], Awaitable[Any]] | None = None
        self._wakeup: asyncio.Event | None = None
        self._stopping = False

    @property
    def running(self) -> bool:
        return self._worker is not None and not self._stopping

    @property
    def pending(self) -> int:
        """排队中的任务数（不含正在执行的那个）。"""
        return sum(queue.qsize() for queue in self._queues)

    async def start(self, handler: Callable[[Any], Awaitable[Any]]) -> None:
        """启动 worker。handler 收到任务的 item，返回结果。"""
        if self._worker is not None and not self._stopping:
            raise RuntimeError("队列已经启动")
        self._handler = handler
        self._wakeup = asyncio.Event()
        self._stopping = False
        self._worker = asyncio.create_task(self._run())

    async def _submit(self, item: Any, queue: asyncio.Queue[Job]) -> Any:
        if not self.running:
            raise QueueStopped("队列未运行")
        job = Job(item)
        queue.put_nowait(job)
        self._wakeup.set()
        return await job.future

    async def stop(self) -> None:
        """等当前任务做完后结束 worker；仍在排队的任务以 QueueStopped 结束。"""
        if self._worker is None:
            return
        self._stopping = True
        self._wakeup.set()
        try:
            await self._worker
        finally:
            self._worker = None
        for queue in self._queues:
            while not queue.empty():
                job = queue.get_nowait()
                if not job.future.done():
                    job.future.set_exception(QueueStopped("服务正在停止"))

    async def _next(self) -> Job | None:
        """取下一个任务；停止后不再取新任务。"""
        while True:
            if self._stopping:
                return None
            for queue in self._queues:
                if not queue.empty():
                    return queue.get_nowait()
            self._wakeup.clear()
            # 两步之间可能有新任务入队：入队会设置唤醒标记，这里的等待随即返回。
            await self._wakeup.wait()

    async def _run(self) -> None:
        while True:
            job = await self._next()
            if job is None:
                return
            try:
                job.future.set_result(await self._handler(job.item))
            except asyncio.CancelledError:
                if not job.future.done():
                    job.future.set_exception(QueueStopped("服务正在停止"))
                raise
            except Exception as exc:
                log.exception("队列任务失败")
                if not job.future.done():
                    job.future.set_exception(exc)


class OnlineQueue(_Worker):
    """/embed 专用的高优先队列。

    独占一个 worker 与常驻的 embedding 模型实例，不进入离线串行队列。
    同一队列内 "query" 优先于 "index"：批量建库的写入向量化不会拖慢用户提问。
    """

    QUERY = "query"
    INDEX = "index"

    def __init__(self) -> None:
        super().__init__((asyncio.Queue(), asyncio.Queue()))

    async def submit(self, item: Any, priority: str) -> Any:
        """提交一个向量化任务并等待结果。priority 为 "query" 或 "index"。"""
        if priority not in (self.QUERY, self.INDEX):
            raise ValueError(f"未知的优先级：{priority!r}")
        # 查询队列排在前面，所以每次取任务时查询都优先于建库写入。
        queue = self._queues[0] if priority == self.QUERY else self._queues[1]
        return await self._submit(item, queue)


class OfflineQueue(_Worker):
    """重型加工的串行队列。

    同一时间只执行一个任务（同一时间只有一个重型模型在算）。
    """

    def __init__(self) -> None:
        super().__init__((asyncio.Queue(),))
        self._current: Any = None

    @property
    def idle(self) -> bool:
        """没有排队或执行中的任务。Go 侧据此判断是否可以做空闲回收重启。"""
        return self._current is None and self.pending == 0

    async def submit(self, item: Any) -> Any:
        return await self._submit(item, self._queues[0])

    async def start(self, handler: Callable[[Any], Awaitable[Any]]) -> None:
        async def tracked(item: Any) -> Any:
            self._current = item
            try:
                return await handler(item)
            finally:
                self._current = None

        await super().start(tracked)
