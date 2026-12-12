"""用本地演练数据测量 Picus 控制台冷启动，需 Python 3.10+、Playwright 和 Chromium。

先在当前进程设置 PICUS_LAB_PASSWORD，可选 PICUS_LAB_USERNAME（默认 admin）。
python tools/web-perf.py --base http://127.0.0.1:15380 --rounds 5 --out baseline.json
同一后端的两个本地生产构建可加 --compare http://127.0.0.1:15381 交替测量。

data_ms 为导航至首个业务目标在视口中可见的帧，click_ms 为实际收到可信点击的时间，
effect_ms 为路由命中目标或同一按钮选中后的首帧。后两项含自动化等待，不代表详情加载完毕。
js_bytes 是数据出现前已加载脚本的编码正文大小，不含响应头。缺数据或点击无效会返回非零。
测试禁用缓存、减少动画，登录后只允许同源 GET，结果不记录业务内容或认证信息。
"""

import argparse
import json
import os
import re
import statistics
from contextlib import suppress
from pathlib import Path

from playwright.sync_api import Error, sync_playwright

TARGETS = {
    "/": 'main a[href="/incidents"] .watch-number',
    "/incidents": 'main tbody a[href^="/incidents/"]',
    "/reports": 'main h2 a[href^="/reports/"]',
    "/devices": "main tbody td:first-child button:not([aria-current=true])",
    "/topology": 'main .react-flow__node:not([data-id^="collapsed:"]) button.flow-card[aria-pressed=false]',
}
VIEWPORT = {"width": 1440, "height": 900}
NETWORK = {"offline": False, "latency": 60, "downloadThroughput": 1250000, "uploadThroughput": 500000}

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
        const marks = window.picusPerf ??= {
            data_ms: Math.round(performance.now()),
            js_bytes: performance.getEntriesByType('resource')
                .filter(e => /\.js(?:\?|$)/.test(e.name))
                .reduce((sum, e) => sum + e.encodedBodySize, 0)
        };
        if (!target.contains(document.elementFromPoint(x, y))) continue;
        target.addEventListener('click', event => {
            if (!event.isTrusted) return;
            marks.click_ms = Math.round(performance.now());
            const href = target.href;
            function check() {
                const selected = target.isConnected && target.matches('[aria-current=true],[aria-pressed=true]');
                if (href ? location.href === href : selected) marks.effect_ms = Math.round(performance.now());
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


def measure(browser, base, cookies, path):
    context = browser.new_context(viewport=VIEWPORT, locale="zh-CN", reduced_motion="reduce", service_workers="block")
    stage = "navigation"
    page = None
    try:
        context.add_cookies(cookies)

        def read_only(route):
            if route.request.method == "GET" and route.request.url.startswith(base + "/"):
                route.continue_()
            else:
                route.abort()

        context.route("**/*", read_only)
        context.add_init_script("""
            sessionStorage.setItem('picus.skipPasswordPrompt','1');
            localStorage.setItem('picus.lang','zh-CN');
        """)
        page = context.new_page()
        page.set_default_timeout(15000)
        cdp = context.new_cdp_session(page)
        cdp.send("Network.enable")
        cdp.send("Network.setCacheDisabled", {"cacheDisabled": True})
        cdp.send("Network.emulateNetworkConditions", NETWORK)
        page.goto(base + path, wait_until="commit")
        stage = "data"
        target = page.wait_for_function(OBSERVE, arg=TARGETS[path]).as_element()
        stage = "click"
        target.click()
        stage = "effect"
        page.wait_for_function("() => window.picusPerf?.effect_ms")
        return page.evaluate("window.picusPerf")
    except Error as exc:
        result = {"failed": stage, "error": type(exc).__name__}
        if page and not page.is_closed():
            with suppress(Error):
                result.update(page.evaluate("window.picusPerf || {}"))
        return result
    finally:
        context.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--base", type=local_url, required=True)
    parser.add_argument("--compare", type=local_url)
    parser.add_argument("--rounds", type=int, default=5)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    password = os.environ.pop("PICUS_LAB_PASSWORD", "")
    if not password or args.rounds < 1 or args.base == args.compare:
        parser.error("请设置 PICUS_LAB_PASSWORD，轮次须为正数，对比地址须不同")
    bases = [args.base] + ([args.compare] if args.compare else [])
    samples = []
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch()
        version = browser.version
        cookies = login(browser, args.base, password)
        for index in range(args.rounds):
            for path in TARGETS:
                for base in (bases if index % 2 == 0 else reversed(bases)):
                    result = measure(browser, base, cookies, path)
                    samples.append({"round": index + 1, "base": base, "path": path, **result})
                    print(index + 1, base, path, result, flush=True)
        browser.close()

    summary = []
    for base in bases:
        for path in TARGETS:
            good = [s for s in samples if s["base"] == base and s["path"] == path and "failed" not in s]
            medians = {
                key: statistics.median(s[key] for s in good)
                for key in ("data_ms", "click_ms", "effect_ms", "js_bytes") if good
            }
            summary.append({"base": base, "path": path, "passed": len(good), "median": medians})
    report = {"chromium": version, "viewport": VIEWPORT, "network": NETWORK, "rounds": args.rounds,
              "summary": summary, "samples": samples}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    return int(any("failed" in sample for sample in samples))


if __name__ == "__main__":
    raise SystemExit(main())
