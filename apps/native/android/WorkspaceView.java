package io.recally.dex;

import android.app.Activity;
import android.app.Fragment;
import android.app.FragmentManager;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.Context;
import android.content.ContextWrapper;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Bundle;
import android.os.Message;
import android.os.Process;
import android.util.Base64;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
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
import android.widget.TextView;
import androidx.webkit.Profile;
import androidx.webkit.ProfileStore;
import androidx.webkit.WebViewCompat;
import androidx.webkit.WebViewFeature;
import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicLong;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** NSGo sets the configuration once per pane. Only local pages have the Dex API bridge. */
public final class WorkspaceView extends FrameLayout {
    public interface Listener {
        void settings();
        void failure();
        void blocked();
        void external(String url);
        void localMessage(String json);
        void localStatic(String json);
        void hostMessage(String json);
        void hostReset();
        void finished();
        void authRequired();
    }

    private Uri origin;
    private boolean local;
    private boolean allowSharedFallback;
    private String initialURL;
    private String authToken;
    private CookieManager cookieManager;
    private Listener events;
    private volatile WebView page;
    private FilePickerFragment filePicker;
    private String hostToken; // Only the UI thread reads or changes the token.
    private final AtomicLong requestID = new AtomicLong();
    private final Map<String, CompletableFuture<JSONObject>> requests = new ConcurrentHashMap<>();

    public WorkspaceView(Context context) {
        super(context);
    }

    public void setOnWorkspaceListener(Listener listener) { events = listener; }

    public void clearProfile(String target) {
        if (target == null || target.isEmpty() || !WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE)) {
            return;
        }
        try {
            String profileName = "dex-ws-" + UUID.nameUUIDFromBytes(target.getBytes(StandardCharsets.UTF_8));
            ProfileStore.getInstance().deleteProfile(profileName);
        } catch (RuntimeException | LinkageError ignored) {
            // Non-current profile may not exist yet or the provider rejected deletion.
        }
    }

    public void setDark(boolean dark) {}

    public void setConfig(String raw) {
        if (origin != null) return;
        try {
            JSONObject config = new JSONObject(raw);
            String address = config.getString("origin");
            String path = config.getString("path");
            if (!path.startsWith("/") || path.startsWith("//") || path.indexOf('\\') >= 0) {
                events.failure();
                return;
            }
            local = "local".equals(address);
            allowSharedFallback = config.optBoolean("allowSharedFallback", false);
            authToken = config.getString("token");
            String base = local ? "https://local.dex.internal" : address;
            origin = Uri.parse(base);
            initialURL = base + path;
        } catch (JSONException err) {
            events.failure();
            return;
        }
        if (isAttachedToWindow()) mount();
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (origin != null) mount();
    }

    private void mount() {
        if (page != null) return;
        WebView view = new WebView(getContext());
        CookieManager cookies = null;
        if (WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE)) {
            String workspace = local ? "local" : origin.toString();
            String profileName = "dex-ws-" + UUID.nameUUIDFromBytes(workspace.getBytes(StandardCharsets.UTF_8));
            boolean isolated = false;
            try {
                WebViewCompat.setProfile(view, profileName);
                Profile profile = WebViewCompat.getProfile(view);
                if (profile != null && profileName.equals(profile.getName())) {
                    cookies = profile.getCookieManager();
                    isolated = cookies != null;
                }
            } catch (RuntimeException | LinkageError unavailable) {
                isolated = false;
            }
            if (!isolated) {
                view.destroy();
                if (!allowSharedFallback) {
                    events.failure();
                    return;
                }
                view = new WebView(getContext());
                cookies = CookieManager.getInstance();
            }
        } else {
            if (!allowSharedFallback) {
                view.destroy();
                events.failure();
                return;
            }
            cookies = CookieManager.getInstance();
        }
        page = view;
        cookieManager = cookies;
        // Until the page paints, show the NSGo workspace canvas behind this view.
        page.setBackgroundColor(Color.TRANSPARENT);
        WebSettings prefs = page.getSettings();
        prefs.setJavaScriptEnabled(true);
        prefs.setDomStorageEnabled(true);
        prefs.setAllowFileAccess(false);
        prefs.setAllowContentAccess(false);
        prefs.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        prefs.setSupportMultipleWindows(true); // Send popup requests to onCreateWindow so they can be denied.
        prefs.setUserAgentString(prefs.getUserAgentString() +
            " DexWorkspace/1 DexPlatform/Android DexShell/2 DexArtifactViewer/1 DexTailRemoteRecall/1");
        cookieManager.setAcceptThirdPartyCookies(page, false);
        page.setWebViewClient(new Client());
        page.setWebChromeClient(new Chrome());
        page.addJavascriptInterface(new HostInterface(page), "dexHost");
        if (local) page.addJavascriptInterface(new LocalInterface(page), "dexLocal");
        addView(page, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        if (local || authToken.isEmpty()) {
            page.loadUrl(initialURL);
            return;
        }
        String cookie = "dex_session=" + authToken + "; Path=/; HttpOnly; SameSite=Strict" +
            ("https".equals(origin.getScheme()) ? "; Secure" : "");
        WebView mounting = page;
        CookieManager targetCookies = cookieManager;
        targetCookies.setCookie(origin.toString(), cookie, stored -> {
            if (page != mounting) return;
            if (!Boolean.TRUE.equals(stored)) {
                events.failure();
                return;
            }
            targetCookies.flush();
            mounting.loadUrl(initialURL);
        });
    }

    @Override protected void onDetachedFromWindow() {
        resetHost();
        if (page != null) {
            WebView old = page;
            page = null;
            if (filePicker != null) filePicker.cancel(old);
            filePicker = null;
            old.removeJavascriptInterface("dexHost");
            if (local) {
                old.removeJavascriptInterface("dexLocal");
                for (CompletableFuture<JSONObject> request : requests.values()) request.cancel(false);
                requests.clear();
            }
            old.stopLoading();
            old.setWebViewClient(new WebViewClient());
            removeView(old);
            old.destroy();
        }
        super.onDetachedFromWindow();
    }

    private final class Chrome extends WebChromeClient {
        @Override public boolean onCreateWindow(WebView view, boolean isDialog, boolean isUserGesture, Message result) {
            return false;
        }

        @Override public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
            if (view != page || !isAttachedToWindow()) return false;
            Context context = view.getContext();
            while (context instanceof ContextWrapper && !(context instanceof Activity)) {
                context = ((ContextWrapper) context).getBaseContext();
            }
            if (!(context instanceof Activity)) return false;
            Activity activity = (Activity) context;
            if (activity.isFinishing() || activity.isDestroyed()) return false;
            FragmentManager fragments = activity.getFragmentManager();
            if (fragments.isStateSaved()) return false;
            if (filePicker == null) {
                String tag = FilePickerFragment.class.getName();
                filePicker = (FilePickerFragment) fragments.findFragmentByTag(tag);
                if (filePicker == null) {
                    filePicker = new FilePickerFragment();
                    fragments.beginTransaction().add(filePicker, tag).commitNow();
                }
            }
            return filePicker.pick(view, callback, params);
        }
    }

    public static final class FilePickerFragment extends Fragment {
        private static final int REQUEST_CODE = 1;
        private boolean picking;
        private WebView owner;
        private ValueCallback<Uri[]> callback;

        @Override public void onCreate(Bundle state) {
            super.onCreate(state);
            picking = state != null && state.getBoolean("picking");
        }

        @Override public void onSaveInstanceState(Bundle state) {
            super.onSaveInstanceState(state);
            state.putBoolean("picking", picking);
        }

        private boolean pick(WebView view, ValueCallback<Uri[]> next, WebChromeClient.FileChooserParams params) {
            if (picking) return false;
            Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*");
            if (params.getMode() == WebChromeClient.FileChooserParams.MODE_OPEN_MULTIPLE) {
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            }
            ArrayList<String> types = new ArrayList<>();
            for (String accept : params.getAcceptTypes()) {
                for (String entry : accept.split(",")) {
                    String type = entry.trim();
                    if (type.indexOf('/') > 0 && !type.endsWith("/")) types.add(type);
                }
            }
            if (!types.isEmpty()) intent.putExtra(Intent.EXTRA_MIME_TYPES, types.toArray(new String[0]));

            picking = true;
            owner = view;
            callback = next;
            try {
                startActivityForResult(intent, REQUEST_CODE);
            } catch (ActivityNotFoundException e) {
                picking = false;
                finish(null);
            }
            return true;
        }

        private void cancel(WebView view) {
            // Keep the request slot until its result arrives, even when the page is gone.
            if (owner == view) finish(null);
        }

        private void finish(Uri[] uris) {
            ValueCallback<Uri[]> done = callback;
            callback = null;
            owner = null;
            if (done != null) done.onReceiveValue(uris);
        }

        @Override public void onActivityResult(int request, int result, Intent data) {
            super.onActivityResult(request, result, data);
            if (request != REQUEST_CODE || !picking) return;
            picking = false;
            if (callback == null) return;
            LinkedHashSet<Uri> uris = new LinkedHashSet<>();
            if (result == Activity.RESULT_OK && data != null) {
                ClipData clip = data.getClipData();
                if (clip != null) {
                    for (int i = 0; i < clip.getItemCount(); i++) {
                        addReadable(uris, clip.getItemAt(i).getUri());
                    }
                }
                addReadable(uris, data.getData());
            }
            finish(uris.isEmpty() ? null : uris.toArray(new Uri[0]));
        }

        private void addReadable(LinkedHashSet<Uri> uris, Uri uri) {
            // Require a read grant for the URI. Do not use the app's own provider access.
            if (uri != null && "content".equals(uri.getScheme()) &&
                getActivity().checkUriPermission(uri, Process.myPid(), Process.myUid(), Intent.FLAG_GRANT_READ_URI_PERMISSION)
                    == PackageManager.PERMISSION_GRANTED) {
                uris.add(uri);
            }
        }
    }

    public void eval(String js) {
        if (local && page != null) page.evaluateJavascript(js, null);
    }

    public void hostEvent(String json) {
        if (page == null || hostToken == null) return;
        String script = "if (window.__dexHostToken !== " + JSONObject.quote(hostToken) + ") return;" +
            "const {name, detail} = JSON.parse(" + JSONObject.quote(json) + ");" +
            "window.dispatchEvent(new CustomEvent(name, {detail}));";
        evaluateHost(page, script);
    }

    private void evaluateHost(WebView view, String script) {
        String expected = origin.getScheme() + "://" + origin.getEncodedAuthority();
        view.evaluateJavascript("(() => {if (location.origin === " + JSONObject.quote(expected) +
            ") {" + script + "}})()", null);
    }

    private void resetHost() {
        closeViewer();
        hostToken = null;
        if (events != null) events.hostReset();
    }

    public void staticResult(String json) {
        if (!local) return;
        try {
            JSONObject result = new JSONObject(json);
            CompletableFuture<JSONObject> request = requests.remove(result.getString("id"));
            if (request != null) request.complete(result.getJSONObject("response"));
        } catch (JSONException ignored) {
            // The request deadline releases the interception thread on a bad response.
        }
    }
    private View viewer;
    private View viewerRecall;

    private View createViewer(String url) {
        WebView view = null;
        try {
            if (origin != null && WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE)) {
                // Use the Dex workspace identity, including its port, never the Viewer hostname.
                String workspace = local ? "local" : origin.toString();
                String profile = "dex-viewer-" + UUID.nameUUIDFromBytes(workspace.getBytes(StandardCharsets.UTF_8));
                view = new WebView(getContext());
                WebViewCompat.setProfile(view, profile);
                if (profile.equals(WebViewCompat.getProfile(view).getName())) return loadViewer(view, url);
            }
        } catch (RuntimeException | LinkageError unavailable) {
            // A provider can reject profile creation even if it reports support.
        }
        if (view != null) view.destroy();
        TextView message = new TextView(getContext());
        message.setGravity(Gravity.CENTER);
        message.setText("Remote desktop is disabled because this workspace cannot be isolated. Update Android System WebView and try again.");
        return message;
    }

    private WebView loadViewer(WebView view, String url) {
        WebSettings prefs = view.getSettings();
        prefs.setJavaScriptEnabled(true);
        prefs.setDomStorageEnabled(true);
        prefs.setAllowFileAccess(false);
        prefs.setAllowContentAccess(false);
        prefs.setMediaPlaybackRequiresUserGesture(false);
        prefs.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        view.setWebViewClient(new WebViewClient());
        view.setWebChromeClient(new WebChromeClient());
        view.loadUrl(url);
        return view;
    }

    private void closeViewerRecall() {
        if (viewerRecall == null) return;
        removeView(viewerRecall);
        viewerRecall = null;
    }

    private void updateViewerRecall(FrameLayout.LayoutParams frame, boolean recall) {
        if (!recall || viewer == null) {
            closeViewerRecall();
            return;
        }
        float density = getResources().getDisplayMetrics().density;
        int btnW = Math.round(44 * density);
        int btnH = Math.round(44 * density);
        int inset = Math.round(8 * density);
        if (viewerRecall == null) {
            TextView pill = new TextView(getContext());
            pill.setText("\u22EF");
            pill.setTextColor(Color.argb(242, 255, 255, 255));
            pill.setGravity(Gravity.CENTER);
            pill.setContentDescription("Show desktop controls");
            pill.setClickable(true);
            pill.setFocusable(true);
            pill.setElevation(8 * density);
            GradientDrawable bg = new GradientDrawable();
            bg.setColor(Color.argb(184, 30, 30, 30));
            bg.setCornerRadius(22 * density);
            pill.setBackground(bg);
            pill.setOnClickListener(v -> hostEvent("{\"name\":\"dex-native-tailremote-recall\",\"detail\":true}"));
            viewerRecall = pill;
            addView(viewerRecall);
        }
        FrameLayout.LayoutParams layout = new FrameLayout.LayoutParams(btnW, btnH);
        layout.leftMargin = Math.max(frame.leftMargin + inset, frame.leftMargin + frame.width - btnW - inset);
        layout.topMargin = frame.topMargin + inset;
        viewerRecall.setLayoutParams(layout);
        viewerRecall.bringToFront();
    }

    private void closeViewer() {
        closeViewerRecall();
        if (viewer == null) return;
        if (viewer instanceof WebView) ((WebView) viewer).stopLoading();
        removeView(viewer);
        if (viewer instanceof WebView) ((WebView) viewer).destroy();
        viewer = null;
    }

    // Accepts the bare Tailnet HTTPS origin and the official Direct token
    // links (`/t/<token>` or a single `?token=`) on an IP-literal LAN/VPN
    // host over HTTP; anything else never reaches a Viewer.
    private static boolean validViewerURL(String url) {
        Uri uri = Uri.parse(url);
        if (uri.getHost() == null || uri.getUserInfo() != null || uri.getFragment() != null) return false;
        String path = uri.getEncodedPath() == null ? "" : uri.getEncodedPath();
        boolean root = path.isEmpty() || "/".equals(path);
        if ("https".equals(uri.getScheme())) return uri.getQuery() == null && root;
        if (!"http".equals(uri.getScheme())) return false;
        String host = uri.getHost();
        if ("127.0.0.1".equals(host)) return uri.getQuery() == null && root;
        String[] octets = host.split("\\.", -1);
        if (octets.length != 4) return false;
        int[] ip = new int[4];
        try {
            for (int i = 0; i < 4; i++) {
                ip[i] = Integer.parseInt(octets[i]);
                if (ip[i] < 0 || ip[i] > 255) return false;
            }
        } catch (NumberFormatException invalid) {
            return false;
        }
        if (ip[0] == 127 || ip[0] == 0 || ip[0] >= 224 || (ip[0] == 169 && ip[1] == 254)) return false;
        if (path.matches("/[tT]/[A-Za-z0-9_-]{4,128}")) return uri.getQuery() == null;
        return root && uri.getQuery() != null && uri.getQuery().matches("token=[A-Za-z0-9_-]{4,128}");
    }

    // TailRemote Direct pages are plain HTTP on the host LAN. The app has
    // no broad cleartext allowance, so a validated Direct address opens in
    // the system browser; the embedded Viewer only ever loads HTTPS
    // Tailnet origins (and loopback for local fixtures).
    private static boolean isDirectHTTP(String url) {
        Uri uri = Uri.parse(url);
        return "http".equals(uri.getScheme()) && !"127.0.0.1".equals(uri.getHost());
    }

    private void openExternalViewer(String url) {
        try {
            Intent intent = new Intent(Intent.ACTION_VIEW, Uri.parse(url));
            intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            getContext().startActivity(intent);
        } catch (RuntimeException ignored) {
            // No browser can open the Direct address; the Dex panel stays up
            // with its network guidance instead of a blank WebView.
        }
    }

    private boolean viewerMessage(String json) {
        try {
            JSONObject m = new JSONObject(json);
            String op = m.optString("op");
            if ("tailRemoteExternal".equals(op)) {
                String external = m.optString("url");
                if (validViewerURL(external) && isDirectHTTP(external)) openExternalViewer(external);
                return true;
            }
            if (!"tailRemote".equals(op)) return false;
            double width = m.optDouble("width", 0), height = m.optDouble("height", 0);
            if (width <= 0 || height <= 0) {
                closeViewer();
                return true;
            }
            String url = m.optString("url");
            if (!url.isEmpty()) {
                closeViewer();
                if (!validViewerURL(url)) return true;
                if (isDirectHTTP(url)) {
                    openExternalViewer(url);
                    return true;
                }
                viewer = createViewer(url);
                addView(viewer);
            }
            if (viewer != null) {
                FrameLayout.LayoutParams frame = new FrameLayout.LayoutParams(
                    (int)Math.round(width * getWidth()), (int)Math.round(height * getHeight()));
                frame.leftMargin = (int)Math.round(m.optDouble("x", 0) * getWidth());
                frame.topMargin = (int)Math.round(m.optDouble("y", 0) * getHeight());
                viewer.setLayoutParams(frame);
                updateViewerRecall(frame, m.optBoolean("recall", false));
            }
            return true;
        } catch (JSONException invalid) {
            return false;
        }
    }


    public final class HostInterface {
        private final WebView owner;
        HostInterface(WebView owner) { this.owner = owner; }

        @JavascriptInterface public void postMessage(String token, String json) {
            post(() -> {
                if (owner == page && hostToken != null && hostToken.equals(token) && events != null) {
                    if (!viewerMessage(json)) events.hostMessage(json);
                }
            });
        }
    }

    public final class LocalInterface {
        private final WebView owner;
        LocalInterface(WebView owner) { this.owner = owner; }

        @JavascriptInterface public void postMessage(String json) {
            post(() -> {
                if (page == owner && events != null) events.localMessage(json);
            });
        }
    }

    private WebResourceResponse localResource(WebView owner, WebResourceRequest req) {
        String id = Long.toString(requestID.incrementAndGet());
        CompletableFuture<JSONObject> reply = new CompletableFuture<>();
        requests.put(id, reply);
        try {
            JSONObject headers = new JSONObject();
            for (Map.Entry<String, String> entry : req.getRequestHeaders().entrySet()) {
                headers.put(entry.getKey(), new JSONArray().put(entry.getValue()));
            }
            String message = new JSONObject().put("op", "static").put("id", id)
                .put("url", req.getUrl().toString()).put("method", req.getMethod())
                .put("headers", headers).toString();
            if (!post(() -> {
                if (page == owner && events != null) events.localStatic(message);
                else reply.cancel(false);
            })) return unavailable();
            JSONObject response = reply.get(20, TimeUnit.SECONDS);
            int status = response.getInt("status");
            // WebResourceResponse rejects redirects. Local resources do not redirect.
            if (status < 200 || (status >= 300 && status < 400)) return unavailable();
            Map<String, String> fields = new HashMap<>();
            JSONObject responseHeaders = response.optJSONObject("headers");
            String contentType = "application/octet-stream";
            if (responseHeaders != null) {
                for (Iterator<String> keys = responseHeaders.keys(); keys.hasNext();) {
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
            return new WebResourceResponse(type[0].trim(), encoding, status, "Local response", fields, new ByteArrayInputStream(body));
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return unavailable();
        } catch (ExecutionException | TimeoutException | JSONException | IllegalStateException | IllegalArgumentException e) {
            return unavailable();
        } finally {
            requests.remove(id);
        }
    }

    private static WebResourceResponse unavailable() {
        return new WebResourceResponse("text/plain", "UTF-8", 503, "Workspace unavailable", null, new ByteArrayInputStream(new byte[0]));
    }

    private boolean inside(Uri url) {
        return "https".equalsIgnoreCase(url.getScheme()) && url.getUserInfo() == null &&
            origin.getHost().equalsIgnoreCase(url.getHost()) &&
            port(url) == port(origin);
    }

    private static int port(Uri url) { return url.getPort() == -1 ? 443 : url.getPort(); }

    // Match the fixed and legacy byte routes used by the workspace API.
    private static boolean rawArtifactPath(String path) {
        if (path == null) return false;
        String[] parts = path.split("/", -1);
        if (parts.length != 6 || !parts[0].isEmpty() || parts[3].isEmpty() || parts[5].isEmpty()) return false;
        String area = Uri.decode(parts[2]);
        String kind = Uri.decode(parts[4]);
        return "api".equals(Uri.decode(parts[1])) && (("artifacts".equals(area) && "versions".equals(kind)) ||
            ("bots".equals(area) && "artifacts".equals(kind)));
    }

    private static WebResourceResponse blocked() {
        return new WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", null, new ByteArrayInputStream(new byte[0]));
    }

    private final class Client extends WebViewClient {
        private final AtomicBoolean flushAfterLogin = new AtomicBoolean();

        @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
            if (view != page || !req.isForMainFrame()) return true;
            Uri url = req.getUrl();
            if (inside(url)) return rawArtifactPath(url.getEncodedPath());
            boolean gesture = req.hasGesture() && !req.isRedirect() && "GET".equals(req.getMethod());
            if (gesture && "dex-workspace://settings".equals(url.toString())) events.settings();
            else if (gesture && "https".equals(url.getScheme()) && url.getHost() != null &&
                url.getUserInfo() == null && (local || (url.getQuery() == null && url.getFragment() == null))) events.external(url.toString());
            else events.blocked();
            return true;
        }

        @Override public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest req) {
            if (inside(req.getUrl())) {
                // App-initiated loads and POSTs can bypass navigation callbacks.
                if (req.isForMainFrame() && rawArtifactPath(req.getUrl().getEncodedPath())) return blocked();
                if (local) return localResource(view, req);
                String path = req.getUrl().getPath();
                if ("POST".equals(req.getMethod()) && "/api/session".equals(path)) {
                    flushAfterLogin.set(true);
                } else if (path != null && path.startsWith("/api/") && flushAfterLogin.get()) {
                    // Chromium can defer disk writes past an abrupt app exit. The first
                    // API request with the login cookie means Chromium accepted it.
                    CookieManager store = cookieManager != null ? cookieManager : CookieManager.getInstance();
                    if (store.getCookie(req.getUrl().toString()) != null && flushAfterLogin.compareAndSet(true, false)) {
                        store.flush();
                    }
                }
                return null;
            }
            return blocked();
        }

        @Override public void onPageStarted(WebView view, String url, Bitmap favicon) {
            if (view == page) {
                if (filePicker != null) filePicker.cancel(view);
                resetHost();
            }
        }

        @Override public void onPageFinished(WebView view, String url) {
            if (view != page || !inside(Uri.parse(url))) return;
            hostToken = UUID.randomUUID().toString();
            evaluateHost(view, "window.__dexHostToken = " + JSONObject.quote(hostToken) + ";" +
                "window.dispatchEvent(new Event('dex-host-ready'));");
            events.finished();
        }

        @Override public void onReceivedError(WebView view, WebResourceRequest req, WebResourceError err) {
            if (view == page && req.isForMainFrame()) events.failure();
        }

        @Override public void onReceivedHttpError(WebView view, WebResourceRequest req, WebResourceResponse response) {
            if (view != page || !req.isForMainFrame() || !inside(req.getUrl())) return;
            if (response.getStatusCode() == 401) {
                view.stopLoading();
                events.authRequired();
            } else if (response.getStatusCode() >= 400) {
                events.failure();
            }
        }

        @Override public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
            if (view == page) events.failure();
            return true;
        }
    }
}
