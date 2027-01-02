package io.recally.dex;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.net.Uri;
import android.util.Base64;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Iterator;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicLong;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** Isolated local-only WebView hosting shared connection, sign-in, switcher, and notice UI. */
public final class ShellView extends FrameLayout {
    public interface Listener {
        void localStatic(String json);
        void shellMessage(String json);
    }

    private static final String SHELL_HOST = "shell.dex.internal";
    private static final String SHELL_ORIGIN = "https://" + SHELL_HOST;
    private static final String SHELL_URL = SHELL_ORIGIN + "/shell.html";

    private Listener events;
    private volatile WebView page;
    private String shellToken;
    private String latestState = "";
    private boolean ready;
    private final AtomicLong requestID = new AtomicLong();
    private final Map<String, CompletableFuture<JSONObject>> requests = new ConcurrentHashMap<>();

    public ShellView(Context context) {
        super(context);
    }

    public void setOnShellListener(Listener listener) { events = listener; }

    public void setDark(boolean dark) {}

    public void setState(String raw) {
        latestState = raw == null ? "" : raw;
        if (ready && page != null) pushState(latestState);
    }

    public void pushState(String raw) {
        latestState = raw == null ? "" : raw;
        if (!ready || page == null || shellToken == null || latestState.isEmpty()) return;
        String script = "if (window.__dexShellToken === " + JSONObject.quote(shellToken) + ") {" +
            "try { const next = JSON.parse(" + JSONObject.quote(latestState) + ");" +
            "window.__dexShellState = next;" +
            "window.dispatchEvent(new CustomEvent('dex-shell-state', {detail: next})); } catch {} }";
        evaluateShell(page, script);
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (page != null) return;
        page = new WebView(getContext());
        page.setBackgroundColor(Color.TRANSPARENT);
        WebSettings prefs = page.getSettings();
        prefs.setJavaScriptEnabled(true);
        prefs.setDomStorageEnabled(false);
        prefs.setDatabaseEnabled(false);
        prefs.setAllowFileAccess(false);
        prefs.setAllowContentAccess(false);
        prefs.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        prefs.setSupportMultipleWindows(true);
        prefs.setUserAgentString(prefs.getUserAgentString() + " DexShellSurface/1 DexPlatform/Android");
        CookieManager.getInstance().setAcceptThirdPartyCookies(page, false);
        page.setWebViewClient(new Client());
        page.setWebChromeClient(new WebChromeClient() {
            @Override public boolean onCreateWindow(WebView view, boolean isDialog, boolean isUserGesture, android.os.Message resultMsg) {
                return false;
            }
        });
        page.addJavascriptInterface(new ShellInterface(page), "dexShell");
        addView(page, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        page.loadUrl(SHELL_URL);
    }

    @Override protected void onDetachedFromWindow() {
        ready = false;
        shellToken = null;
        if (page != null) {
            WebView old = page;
            page = null;
            old.stopLoading();
            old.removeJavascriptInterface("dexShell");
            removeView(old);
            old.destroy();
        }
        requests.values().forEach(f -> f.cancel(true));
        requests.clear();
        super.onDetachedFromWindow();
    }

    public void staticResult(String json) {
        try {
            JSONObject result = new JSONObject(json);
            CompletableFuture<JSONObject> req = requests.remove(result.getString("id"));
            if (req != null) req.complete(result.getJSONObject("response"));
        } catch (JSONException ignored) {}
    }

    private void evaluateShell(WebView view, String script) {
        view.evaluateJavascript("(() => { if (location.origin === " + JSONObject.quote(SHELL_ORIGIN) + ") { " + script + " } })()", null);
    }

    private static boolean allowedOrigin(Uri url) {
        return url != null && "https".equalsIgnoreCase(url.getScheme()) &&
            url.getUserInfo() == null && SHELL_HOST.equalsIgnoreCase(url.getHost()) &&
            (url.getPort() == -1 || url.getPort() == 443);
    }

    private static WebResourceResponse blocked() {
        return new WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", null, new ByteArrayInputStream(new byte[0]));
    }

    private WebResourceResponse localResource(WebResourceRequest req) {
        String method = req.getMethod();
        if (!"GET".equals(method) && !"HEAD".equals(method)) return blocked();
        String id = Long.toString(requestID.incrementAndGet());
        CompletableFuture<JSONObject> pending = new CompletableFuture<>();
        requests.put(id, pending);
        try {
            JSONObject envelope = new JSONObject();
            envelope.put("id", id);
            envelope.put("method", method);
            envelope.put("url", req.getUrl().getEncodedPath());
            envelope.put("headers", new JSONObject());
            if (events != null) post(() -> events.localStatic(envelope.toString()));
            JSONObject response = pending.get(10, TimeUnit.SECONDS);
            int status = response.getInt("status");
            Map<String, String> fields = new HashMap<>();
            String contentType = "text/plain";
            JSONObject headers = response.optJSONObject("headers");
            if (headers != null) {
                Iterator<String> keys = headers.keys();
                while (keys.hasNext()) {
                    String key = keys.next();
                    JSONArray values = headers.getJSONArray(key);
                    StringBuilder joined = new StringBuilder();
                    for (int i = 0; i < values.length(); i++) {
                        if (i != 0) joined.append(", ");
                        joined.append(values.getString(i));
                    }
                    fields.put(key, joined.toString());
                    if ("Content-Type".equalsIgnoreCase(key)) contentType = joined.toString();
                }
            }
            String[] type = contentType.split(";", 2);
            String encoding = type.length == 2 && type[1].trim().equalsIgnoreCase("charset=utf-8") ? "UTF-8" : null;
            byte[] body = Base64.decode(response.optString("body"), Base64.DEFAULT);
            return new WebResourceResponse(type[0].trim(), encoding, status, "Shell response", fields, new ByteArrayInputStream(body));
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return new WebResourceResponse("text/plain", "UTF-8", 503, "Unavailable", null, new ByteArrayInputStream(new byte[0]));
        } catch (ExecutionException | TimeoutException | JSONException | IllegalArgumentException e) {
            return new WebResourceResponse("text/plain", "UTF-8", 503, "Unavailable", null, new ByteArrayInputStream(new byte[0]));
        } finally {
            requests.remove(id);
        }
    }

    private final class ShellInterface {
        private final WebView owner;
        ShellInterface(WebView owner) { this.owner = owner; }

        @JavascriptInterface public void postMessage(String token, String json) {
            post(() -> {
                if (page != owner || shellToken == null || !shellToken.equals(token) || json == null) return;
                try {
                    JSONObject probe = new JSONObject(json);
                    if ("ready".equals(probe.optString("op"))) {
                        ready = true;
                        pushState(latestState);
                        return;
                    }
                } catch (JSONException ignored) {
                    return;
                }
                if (events != null) events.shellMessage(json);
            });
        }
    }

    private final class Client extends WebViewClient {
        @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
            if (view != page || !req.isForMainFrame()) return true;
            return !allowedOrigin(req.getUrl());
        }

        @Override public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest req) {
            if (!allowedOrigin(req.getUrl())) return blocked();
            return localResource(req);
        }

        @Override public void onPageStarted(WebView view, String url, Bitmap favicon) {
            if (view == page) {
                ready = false;
                shellToken = null;
            }
        }

        @Override public void onPageFinished(WebView view, String url) {
            if (view != page || !allowedOrigin(Uri.parse(url))) return;
            shellToken = UUID.randomUUID().toString();
            ready = true;
            evaluateShell(view, "window.__dexShellToken = " + JSONObject.quote(shellToken) + ";" +
                "window.dispatchEvent(new Event('dex-shell-ready'));");
            pushState(latestState);
        }
    }
}
