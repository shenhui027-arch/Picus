"""用本地演练数据测量 Picus 控制台冷启动，需 Python 3.10+、Playwright 和 Chromium。

先在当前进程设置 PICUS_LAB_PASSWORD，可选 PICUS_LAB_USERNAME（默认 admin）。
python tools/web-perf.py --base http://127.0.0.1:15380 --rounds 5 --out baseline.json
同一后端的两个本地生产构建可加 --compare http://127.0.0.1:15381 交替测量。
加 --report 1 --version 1 可同时测量指定报告的最新页和历史版本。正文块出现后点击返回画廊。
加 --incident 5 可测量已有调查证据的事件。等证据行可见后点击展开，记录展开状态生效的时间。
加 --services 测量首个服务链接出现和点击跳转。--max-long-task-ms 限制各入口首屏长任务累计耗时的中位数。
加 --min-services 1000 核验演练规模和报告导航计数，自动测服务页。--screenshots 目录 在计时后另存两种视口的首屏。
加 --service-focus 单独复测拓扑、服务清单和六小时服务查询。结果中的请求时序只记录接口类别、耗时和字节数。
配合 --service-focus 和 --min-services 可加 --history-prometheus http://127.0.0.1:端口 核验六小时历史。
截图可能含业务信息，只应在隔离演练库中使用。
可用 --max-js-kib 640 --max-data-ms 2500 检查每页中位数，比较时只约束新版。超出预算时仍写结果并返回非零。

data_ms 为导航至首个业务目标在视口中可见的帧，click_ms 为实际收到可信点击的时间，
effect_ms 为路由命中目标或同一按钮选中后的首帧。后两项含自动化等待，不代表详情加载完毕。
js_bytes 是数据出现前已加载脚本的编码正文大小，不含响应头。js_decoded_bytes 为解压后大小。
缺数据或点击无效会返回非零。
long_task_ms 累计到数据出现前已观测到的主线程长任务耗时，不是阻塞时间。
测试禁用缓存、减少动画，登录后只允许同源 GET，结果不记录业务内容或认证信息。
"""

import argparse
import json
import os
import re
import statistics
import time
from contextlib import suppress
from pathlib import Path

from playwright.sync_api import Error, sync_playwright

TARGETS = {
    "/": 'main a[href="/incidents"] .watch-number',
    "/incidents": 'main tbody a[href^="/incidents/"]',
    "/reports": 'main h2 a[href^="/reports/"]',
    "/devices": "main tbody td:first-child button:not([aria-current=true],[aria-expanded=true])",
    "/topology": 'main .react-flow__node:not([data-id^="collapsed:"]) button.flow-card[aria-pressed=false]',
}
VIEWPORT = {"width": 1440, "height": 900}
SERVICE_LINK = 'main tbody a[href^="/services/"]'
NETWORK = {"offline": False, "latency": 60, "downloadThroughput": 1250000, "uploadThroughput": 500000}

# 只有同一条计数序列在桶内至少有两个样本，才计入该桶的服务数。空闲服务也计入。
HISTORY_STEP = 300
HISTORY_BUCKETS = 72
HISTORY_QUERY = (
    'count(count by (service_namespace, service, deployment_environment) '
    '(count_over_time(traces_spanmetrics_calls_total{service!=""}[5m]) >= 2))'
)

# 在浏览器的同一导航时钟上打点。首页必须出现数字，不能把失败占位符计作业务数据。
OBSERVE = r"""
selector => {
    for (const el of document.querySelectorAll(selector)) {
        if (!el.textContent.trim() || (location.pathname === '/' && !/\d/.test(el.textContent))) continue;
        if (!el.checkVisibility({checkOpacity: true, checkVisibilityCSS: true})) continue;
        const box = el.getBoundingClientRect();
        const x = box.x + box.width / 2, y = box.y + box.height / 2;
        if (!box.width || !box.height || x < 0 || y < 0 || x >= innerWidth || y >= innerHeight) continue;
        const target = el.closest('a,button');
        const scripts = performance.getEntriesByType('resource').filter(e => /\.js(?:\?|$)/.test(e.name));
        const marks = window.picusPerf ??= {
            data_ms: Math.round(performance.now()),
            long_task_ms: Math.round(window.picusLongTasks),
            js_bytes: scripts.reduce((sum, e) => sum + e.encodedBodySize, 0),
            js_decoded_bytes: scripts.reduce((sum, e) => sum + e.decodedBodySize, 0)
        };
        if (!target.contains(document.elementFromPoint(x, y))) continue;
        target.addEventListener('click', event => {
            if (!event.isTrusted) return;
            marks.click_ms = Math.round(performance.now());
            const href = target.href;
            function check() {
                const panel = target.getAttribute('aria-controls');
                const expanded = target.matches('[aria-expanded=true]') && panel &&
                    document.getElementById(panel)?.checkVisibility({checkVisibilityCSS: true});
                const selected = target.isConnected && (target.matches('[aria-current=true],[aria-pressed=true]') || expanded);
                const evidenceOpen = target.matches('.investigation-evidence-row button[aria-expanded=true]');
                if (href ? location.href === href : selected || evidenceOpen) marks.effect_ms = Math.round(performance.now());
                else requestAnimationFrame(check);
            }
            requestAnimationFrame(check);
        }, {capture: true, once: true});
        return el;
    }
}
"""


def local_url(value):
    match = re.fullmatch(r"http://127\.0\.0\.1:([1-9][0-9]{0,4})", value)
    if not match or int(match[1]) > 65535:
        raise argparse.ArgumentTypeError("仅接受 http://127.0.0.1:端口")
    return value


def login(browser, base, password):
    context = browser.new_context()
    try:
        response = context.request.post(
            base + "/api/v1/auth/login", headers={"Origin": base}, max_redirects=0,
            data={"username": os.getenv("PICUS_LAB_USERNAME", "admin"), "password": password},
        )
        if not response.ok or not context.cookies():
            raise SystemExit(f"本地登录失败，HTTP {response.status}")
        return context.cookies()
    except Error as exc:
        raise SystemExit(f"连接本地登录接口异常，{type(exc).__name__}") from None
    finally:
        context.close()


def readonly_context(browser, base, cookies, viewport=VIEWPORT, theme="dark"):
    context = browser.new_context(viewport=viewport, locale="zh-CN", color_scheme=theme,
                                  reduced_motion="reduce", service_workers="block")
    context.add_cookies(cookies)

    def read_only(route):
        if route.request.method == "GET" and route.request.url.startswith(base + "/"):
            route.continue_()
        else:
            route.abort()

    context.route("**/*", read_only)
    context.add_init_script("localStorage.setItem('picus.theme', " + json.dumps(theme) + ")")
    context.add_init_script("""
        sessionStorage.setItem('picus.skipPasswordPrompt','1');
        localStorage.setItem('picus.lang','zh-CN');
    """)
    return context


def check_fixture(browser, base, cookies, minimum):
    context = readonly_context(browser, base, cookies)
    try:
        def read(path):
            response = context.request.get(base + "/api/v1/" + path, max_redirects=0)
            if not response.ok:
                raise RuntimeError(f"演练接口请求异常 HTTP {response.status}")
            return response.json()

        end = int(time.time()) - 3
        services = read(f"telemetry/services?start={end-3600}&end={end}&page=1&page_size=25")
        nodes = sum(n["kind"] == "service" for n in read("topology/graph")["nodes"])
        gallery = read("pages")["total"]
        reports = read("nav/counts")["items"]["reports"]
        return {"base": base, "services": services["total"], "topology_services": nodes, "gallery": gallery,
                "navigation": reports.get("counts", {}).get("total") if reports["state"] == "ok" else None,
                "dense": min(nodes, services["total"]) >= minimum and len(services["items"]) == min(25, services["total"])}
    finally:
        context.close()


def history_coverage(payload, end, minimum):
    if not isinstance(payload, dict) or payload.get("status") != "success" or payload.get("warnings", []) != []:
        raise ValueError("历史覆盖率查询响应无效")

    data = payload.get("data")
    if not isinstance(data, dict) or data.get("resultType") != "matrix":
        raise ValueError("历史覆盖率查询结果格式无效")

    result = data.get("result")
    if not isinstance(result, list) or len(result) > 1:
        raise ValueError("历史覆盖率查询序列数量无效")

    step = HISTORY_STEP
    expected = HISTORY_BUCKETS
    start = end - expected * step
    counts = dict.fromkeys(range(start + step, end + 1, step))
    if result:
        series = result[0]
        if not isinstance(series, dict) or series.get("metric") != {} or not isinstance(series.get("values"), list):
            raise ValueError("历史覆盖率查询序列格式无效")

        for sample in series["values"]:
            if not isinstance(sample, list) or len(sample) != 2:
                raise ValueError("历史覆盖率查询样本格式无效")
            timestamp, value = sample
            if type(timestamp) not in (int, float) or timestamp not in counts or counts[timestamp] is not None:
                raise ValueError("历史覆盖率查询样本时间戳无效或重复")
            if not isinstance(value, str) or re.fullmatch(r"[0-9]+", value) is None:
                raise ValueError("历史覆盖率查询样本计数无效")
            counts[timestamp] = int(value)

    covered = sum(count is not None and count >= minimum for count in counts.values())
    return {
        "start": start,
        "end": end,
        "step_seconds": step,
        "min_services": minimum,
        "expected_buckets": expected,
        "covered_buckets": covered,
        "passed": covered == expected,
        "buckets": [{"end": timestamp, "services": count} for timestamp, count in counts.items()],
    }


def check_history(playwright, source, end, minimum):
    params = {"query": HISTORY_QUERY, "start": end - (HISTORY_BUCKETS - 1) * HISTORY_STEP,
              "end": end, "step": HISTORY_STEP}
    request = playwright.request.new_context()
    try:
        response = request.get(source + "/api/v1/query_range", params=params, max_redirects=0)
        if not response.ok:
            return {"passed": False, "error": f"HTTP {response.status}"}
        return history_coverage(response.json(), end, minimum)
    except (Error, ValueError) as exc:
        return {"passed": False, "error": type(exc).__name__}
    finally:
        request.dispose()


def capture(browser, base, cookies, targets, directory):
    results = []
    for width, height, theme in [(1440, 900, "dark"), (390, 844, "light")]:
        context = readonly_context(browser, base, cookies, {"width": width, "height": height}, theme)
        try:
            for path, selector in targets.items():
                page = context.new_page()
                page.set_default_timeout(15000)
                name = (path.strip("/").replace("/", "-").replace("?", "-") or "home") + f"-{width}-{theme}.png"
                result = {"path": path, "file": name}
                results.append(result)
                errors = []
                page.on("pageerror", lambda _: errors.append(True))
                try:
                    page.goto(base + path, wait_until="domcontentloaded")
                    page.locator(selector).first.wait_for(state="visible")
                    page.evaluate("document.fonts.ready")
                    page.screenshot(path=directory / name, animations="disabled")
                    result["overflow"] = page.evaluate("document.documentElement.scrollWidth - innerWidth")
                    if errors or result["overflow"] > 1:
                        result["failed"] = "layout" if result["overflow"] > 1 else "script"
                except Error as exc:
                    result["failed"] = type(exc).__name__
                finally:
                    page.close()
        finally:
            context.close()
    return results


def measure(browser, base, cookies, path, selector):
    context = readonly_context(browser, base, cookies)
    stage = "navigation"
    page = None
    try:
        context.add_init_script("""
            window.picusLongTasks = 0;
            new PerformanceObserver(list => {
                for (const entry of list.getEntries()) window.picusLongTasks += entry.duration;
            }).observe({type: 'longtask', buffered: true});
        """)
        page = context.new_page()
        page.set_default_timeout(15000)
        cdp = context.new_cdp_session(page)
        cdp.send("Network.enable")
        cdp.send("Network.setCacheDisabled", {"cacheDisabled": True})
        cdp.send("Network.emulateNetworkConditions", NETWORK)
        page.goto(base + path, wait_until="commit")
        stage = "data"
        target = page.wait_for_function(OBSERVE, arg=selector).as_element()
        stage = "click"
        target.click()
        stage = "effect"
        page.wait_for_function("() => window.picusPerf?.effect_ms")
        result = page.evaluate("window.picusPerf")
        if path == "/topology" or selector == SERVICE_LINK:
            result["requests"] = page.evaluate("""() => {
                const kinds = {
                    '/api/v1/topology/map': 'map', '/api/v1/topology/graph': 'graph',
                    '/api/v1/telemetry/services': 'metrics', '/api/v1/assets/services': 'identities'
                };
                return performance.getEntriesByType('resource')
                .filter(r => r.startTime <= window.picusPerf.click_ms && kinds[new URL(r.name).pathname])
                .map(r => ({kind:kinds[new URL(r.name).pathname], start_ms:Math.round(r.startTime),
                    wait_ms:Math.round(r.responseStart-r.startTime), end_ms:Math.round(r.responseEnd),
                    bytes:r.encodedBodySize}))
            }""")
        return result
    except Error as exc:
        result = {"failed": stage, "error": type(exc).__name__}
        if page and not page.is_closed():
            with suppress(Error):
                result.update(page.evaluate("window.picusPerf || {}"))
        return result
    finally:
        context.close()


def tail_latency(samples):
    # Nearest rank avoids interpolating a latency never observed in the browser.
    values = sorted(row["data_ms"] for row in samples)
    if not values:
        return {}
    return {"p95_data_ms": values[(95 * len(values) - 1) // 100], "peak_data_ms": values[-1]}


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--base", type=local_url, required=True)
    parser.add_argument("--compare", type=local_url)
    parser.add_argument("--rounds", type=int, default=5)
    parser.add_argument("--report", type=int)
    parser.add_argument("--incident", type=int)
    parser.add_argument("--services", action="store_true")
    parser.add_argument("--min-services", type=int)
    parser.add_argument("--service-focus", action="store_true")
    parser.add_argument("--history-prometheus", type=local_url)
    parser.add_argument("--screenshots", type=Path)
    parser.add_argument("--max-long-task-ms", type=int)
    parser.add_argument("--version", type=int)
    parser.add_argument("--max-js-kib", type=int)
    parser.add_argument("--max-data-ms", type=int)
    parser.add_argument("--max-p95-data-ms", type=int)
    parser.add_argument("--max-peak-data-ms", type=int)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    password = os.environ.pop("PICUS_LAB_PASSWORD", "")
    if not password or args.rounds < 1 or args.base == args.compare:
        parser.error("请设置 PICUS_LAB_PASSWORD，轮次须为正数，对比地址须不同")
    if any(limit is not None and limit < 1 for limit in (args.max_js_kib, args.max_data_ms, args.max_p95_data_ms, args.max_peak_data_ms, args.max_long_task_ms)):
        parser.error("性能预算须为正数")
    targets = {"/topology": TARGETS["/topology"]} if args.service_focus else TARGETS.copy()
    if args.min_services is not None and args.min_services < 1:
        parser.error("演练服务下限须为正数")
    if args.history_prometheus and not (args.service_focus and args.min_services):
        parser.error("--history-prometheus 需要同时指定 --service-focus 和 --min-services")
    if args.services or args.min_services or args.service_focus:
        targets["/services"] = SERVICE_LINK
    if args.service_focus:
        targets["/services?range=21600"] = SERVICE_LINK
    if args.incident is not None:
        if args.incident < 1:
            parser.error("事件编号须为正数")
        targets[f"/incidents/{args.incident}"] = "main #investigation .investigation-evidence-row button[aria-expanded=false]"
    if args.report is not None:
        if args.report < 1:
            parser.error("报告编号须为正数")
        # A title and a back link can both be present before the report data arrives.
        ready = 'main:has([data-block-key]) a[href="/reports"][aria-label]'
        targets[f"/reports/{args.report}"] = ready
    if args.version is not None:
        if args.report is None or args.version < 1:
            parser.error("版本号须为正数，并且需要指定报告编号")
        targets[f"/reports/{args.report}/v/{args.version}"] = ready
    bases = [args.base] + ([args.compare] if args.compare else [])
    samples = []
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch()
        version = browser.version
        cookies = {base: login(browser, base, password) for base in bases}
        history_end = int(time.time()) // HISTORY_STEP * HISTORY_STEP
        for index in range(args.rounds):
            for path, selector in targets.items():
                for base in (bases if index % 2 == 0 else reversed(bases)):
                    result = measure(browser, base, cookies[base], path, selector)
                    samples.append({"round": index + 1, "base": base, "path": path, **result})
                    print(index + 1, base, path, result, flush=True)
        # Run checks after all timed navigations so they cannot warm the application cache.
        fixtures = [check_fixture(browser, base, cookies[base], args.min_services)
                    for base in bases] if args.min_services else []
        history = None
        if args.history_prometheus:
            history = check_history(playwright, args.history_prometheus, history_end, args.min_services)
            history.update(source=args.history_prometheus, query=HISTORY_QUERY)
        shots = capture(browser, bases[-1], cookies[bases[-1]], targets, args.screenshots) if args.screenshots else []
        browser.close()

    summary = []
    for base in bases:
        for path in targets:
            good = [s for s in samples if s["base"] == base and s["path"] == path and "failed" not in s]
            medians = {
                key: statistics.median(s[key] for s in good)
                for key in ("data_ms", "click_ms", "effect_ms", "js_bytes", "js_decoded_bytes", "long_task_ms") if good
            }
            summary.append({"base": base, "path": path, "passed": len(good), "median": medians, **tail_latency(good)})
    report = {"chromium": version, "viewport": VIEWPORT, "network": NETWORK, "rounds": args.rounds,
              "summary": summary, "samples": samples, "fixtures": fixtures, "screenshots": shots}
    if history is not None:
        report["history"] = history
    limits = {}
    if args.max_js_kib:
        limits["js_bytes"] = args.max_js_kib * 1024
    if args.max_data_ms:
        limits["data_ms"] = args.max_data_ms
    if args.max_long_task_ms:
        limits["long_task_ms"] = args.max_long_task_ms
    if args.max_p95_data_ms:
        limits["p95_data_ms"] = args.max_p95_data_ms
    if args.max_peak_data_ms:
        limits["peak_data_ms"] = args.max_peak_data_ms
    exceeded = []
    if limits:
        for row in summary:
            if row["base"] != bases[-1] or row["passed"] != args.rounds:
                continue
            for key, limit in limits.items():
                actual = row[key] if key in row else row["median"][key]
                if actual > limit:
                    exceeded.append({"path": row["path"], "metric": key, "actual": actual})
                    print(f'{row["path"]} {key} {actual} > {limit}', flush=True)
        report["budget"] = {"base": bases[-1], "limits": limits, "exceeded": exceeded}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    invalid = history is not None and not history["passed"]
    if history is not None:
        print("六小时历史", {k: v for k, v in history.items() if k != "buckets"}, flush=True)
    for fixture in fixtures:
        print("演练样本", fixture, flush=True)
        if not fixture["dense"]:
            invalid = True
    if fixtures and fixtures[-1]["gallery"] != fixtures[-1]["navigation"]:
        print("报告画廊与导航计数不一致")
        invalid = True
    for shot in shots:
        if "failed" in shot:
            print("截图检查失败", shot)
    return int(bool(exceeded or invalid) or any("failed" in sample for sample in samples + shots))


if __name__ == "__main__":
    raise SystemExit(main())
