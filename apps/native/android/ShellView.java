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
import androidx.webkit.ProfileStore;
import androidx.webkit.WebViewFeature;
import java.io.ByteArrayInputStream;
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
        void attached();
        void localStatic(String json);
        void shellMessage(String json);
        void profileCleared(String json);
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

    public void setOnShellListener(Listener listener) {
        events = listener;
        if (events != null && isAttachedToWindow()) {
            post(() -> {
                if (events != null && isAttachedToWindow()) events.attached();
            });
        }
    }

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
        if (events != null) post(() -> {
            if (events != null) events.attached();
        });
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

    public void clearProfile(String raw) {
        String id = "";
        boolean supported = WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE);
        boolean ok = false;
        String error = "";
        try {
            JSONObject req = new JSONObject(raw == null ? "{}" : raw);
            id = req.optString("id", "");
            String target = req.optString("target", "");
            if (!supported) {
                ok = true;
            } else if (target.isEmpty()) {
                error = "missing target origin";
            } else {
                String profileName = WorkspaceView.profileNameFor(target);
                ProfileStore.getInstance().deleteProfile(profileName);
                ok = true;
            }
        } catch (JSONException | RuntimeException | LinkageError err) {
            error = err.getMessage() != null ? err.getMessage() : err.getClass().getSimpleName();
        }
        String payload;
        try {
            payload = new JSONObject()
                .put("id", id)
                .put("supported", supported)
                .put("ok", ok)
                .put("error", error)
                .toString();
        } catch (JSONException ignored) {
            return;
        }
        post(() -> {
            if (events != null) events.profileCleared(payload);
        });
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

    private static WebResourceResponse unavailable() {
        return new WebResourceResponse("text/plain", "UTF-8", 503, "Unavailable", null, new ByteArrayInputStream(new byte[0]));
    }

    private WebResourceResponse localResource(WebView owner, WebResourceRequest req) {
        String method = req.getMethod();
        if (!"GET".equals(method) && !"HEAD".equals(method)) return blocked();
        String id = Long.toString(requestID.incrementAndGet());
        CompletableFuture<JSONObject> pending = new CompletableFuture<>();
        requests.put(id, pending);
        try {
            JSONObject headers = new JSONObject();
            for (Map.Entry<String, String> entry : req.getRequestHeaders().entrySet()) {
                headers.put(entry.getKey(), new JSONArray().put(entry.getValue()));
            }
            String path = req.getUrl().getEncodedPath();
            if (path == null || path.isEmpty()) path = "/";
            String query = req.getUrl().getEncodedQuery();
            // Send a relative path so localbridge accepts shell.html without injecting the workspace API shim.
            String targetUrl = query != null && !query.isEmpty() ? path + "?" + query : path;
            String message = new JSONObject()
                .put("op", "static")
                .put("id", id)
                .put("method", method)
                .put("url", targetUrl)
                .put("headers", headers)
                .toString();
            if (!post(() -> {
                if (page == owner && events != null) events.localStatic(message);
                else pending.cancel(false);
            })) return unavailable();
            JSONObject response = pending.get(10, TimeUnit.SECONDS);
            int status = response.getInt("status");
            // WebResourceResponse rejects redirects. Local resources do not redirect.
            if (status < 200 || (status >= 300 && status < 400)) return unavailable();
            Map<String, String> fields = new HashMap<>();
            String contentType = "text/plain";
            JSONObject responseHeaders = response.optJSONObject("headers");
            if (responseHeaders != null) {
                Iterator<String> keys = responseHeaders.keys();
                while (keys.hasNext()) {
                    String key = keys.next();
                    JSONArray values = responseHeaders.getJSONArray(key);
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
            return unavailable();
        } catch (ExecutionException | TimeoutException | JSONException | IllegalStateException | IllegalArgumentException e) {
            return unavailable();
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
            return localResource(view, req);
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
