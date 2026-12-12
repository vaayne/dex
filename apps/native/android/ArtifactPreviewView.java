package io.recally.dex;

import android.content.Context;
import android.net.Uri;
import android.util.Base64;
import android.webkit.CookieManager;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import java.io.ByteArrayInputStream;
import java.util.Collections;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;

/** An in-memory preview, independent of WorkspaceView, its bridge, and its settings. */
public final class ArtifactPreviewView extends FrameLayout {
    public interface Listener { void failure(); }
    private static final String URL = "https://artifact-preview.dex.internal/preview";
    private static final int LIMIT = 5 << 20;
    // Subresources stay in memory; the sandbox also makes document cookies unavailable.
    static final String CSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; "
        + "style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; "
        + "connect-src 'none'; form-action 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'";
    private static final Map<String, String> HEADERS;
    static {
        HashMap<String, String> headers = new HashMap<>();
        headers.put("Content-Type", "text/html; charset=utf-8");
        headers.put("Content-Security-Policy", CSP);
        headers.put("X-Content-Type-Options", "nosniff");
        HEADERS = Collections.unmodifiableMap(headers);
    }

    private static final class PreviewSnapshot {
        final byte[] bytes; // Owned by one snapshot and never modified or returned to JavaScript.
        PreviewSnapshot(byte[] bytes) { this.bytes = bytes; }
    }

    private static final class PreviewClient extends WebViewClient {
        private final AtomicReference<PreviewSnapshot> snapshot;
        private final ArtifactPreviewView owner;
        PreviewClient(AtomicReference<PreviewSnapshot> snapshot, ArtifactPreviewView owner) {
            this.snapshot = snapshot;
            this.owner = owner;
        }
        @Override public WebResourceResponse shouldInterceptRequest(WebView unused, WebResourceRequest request) {
            // WebView calls this on an IO thread. Never touch the owner or the View here.
            PreviewSnapshot current = snapshot.get();
            if (current != null && request.isForMainFrame() && "GET".equals(request.getMethod())
                && URL.equals(request.getUrl().toString())) {
                return new WebResourceResponse("text/html", "UTF-8", 200, "OK", HEADERS,
                    new ByteArrayInputStream(current.bytes));
            }
            return new WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", Collections.emptyMap(),
                new ByteArrayInputStream(new byte[0]));
        }
        @Override public boolean shouldOverrideUrlLoading(WebView unused, WebResourceRequest request) { return true; }
        @Override public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            if (request.isForMainFrame() && URL.equals(request.getUrl().toString())) owner.fail(view);
        }
        @Override public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
            owner.fail(view);
            return true;
        }
    }

    private static final WebChromeClient CHROME = new WebChromeClient() {
        @Override public boolean onShowFileChooser(WebView unused, ValueCallback<Uri[]> result, FileChooserParams options) {
            return false;
        }
        @Override public boolean onCreateWindow(WebView unused, boolean dialog, boolean gesture, android.os.Message result) {
            return false;
        }
        @Override public void onPermissionRequest(PermissionRequest request) { request.deny(); }
        @Override public void onGeolocationPermissionsShowPrompt(String origin, GeolocationPermissions.Callback result) {
            result.invoke(origin, false, false);
        }
    };

    private AtomicReference<PreviewSnapshot> snapshot;
    private WebView page;
    private Listener events;

    public ArtifactPreviewView(Context context) { super(context); }
    public void setOnPreviewListener(Listener listener) { events = listener; }

    /** NSGo sends a bounded Go []byte as base64 JSON via this property. */
    public void setHtml(String encoded) {
        clear();
        if (encoded == null) return;
        try {
            if (encoded.length() > ((LIMIT + 2) / 3) * 4) throw new IllegalArgumentException();
            byte[] bytes = Base64.decode(encoded, Base64.NO_WRAP);
            if (bytes.length > LIMIT) throw new IllegalArgumentException();
            snapshot = new AtomicReference<>(new PreviewSnapshot(bytes));
            if (isAttachedToWindow()) mount();
        } catch (IllegalArgumentException e) {
            if (events != null) events.failure();
        }
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (snapshot != null) mount();
    }

    private void mount() {
        page = new WebView(getContext());
        CookieManager.getInstance().setAcceptThirdPartyCookies(page, false);
        WebSettings settings = page.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(false);
        settings.setDatabaseEnabled(false);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setGeolocationEnabled(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setSupportMultipleWindows(true);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        page.setWebViewClient(new PreviewClient(snapshot, this));
        page.setWebChromeClient(CHROME);
        addView(page, new LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT));
        page.loadUrl(URL);
    }

    private void fail(WebView failed) {
        if (failed != page) return;
        clear();
        if (events != null) events.failure();
    }

    private void clear() {
        if (snapshot != null) {
            snapshot.set(null);
            snapshot = null;
        }
        if (page != null) {
            WebView old = page;
            page = null;
            removeView(old);
            old.destroy();
        }
    }

    @Override protected void onDetachedFromWindow() {
        clear();
        super.onDetachedFromWindow();
    }
}
