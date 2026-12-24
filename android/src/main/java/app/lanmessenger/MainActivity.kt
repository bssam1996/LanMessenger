package app.lanmessenger

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.app.NotificationManager
import android.content.*
import android.content.pm.PackageManager
import android.graphics.Color
import android.net.Uri
import android.os.*
import android.provider.Settings
import android.provider.DocumentsContract
import android.view.*
import android.webkit.*
import android.widget.Toast
import android.window.OnBackInvokedDispatcher
import java.io.ByteArrayInputStream
import org.json.JSONObject

class MainActivity : Activity(), ServiceConnection {
    private lateinit var web: WebView
    private var service: LanService? = null
    private var bound = false
    private var address = ""
    private var peer = ""
    private var picker: ValueCallback<Array<Uri>>? = null
    private var selectingFolder = false
    private var asking = false
    private var visible = false

    // Only our embedded, CSP-protected UI can load in this WebView. No JS bridge.
    @android.annotation.SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(state: Bundle?) {
        if (resources.configuration.uiMode and android.content.res.Configuration.UI_MODE_NIGHT_MASK ==
            android.content.res.Configuration.UI_MODE_NIGHT_YES) {
            setTheme(android.R.style.Theme_Material_NoActionBar)
        }
        super.onCreate(state)
        window.decorView.setBackgroundColor(Color.rgb(22, 77, 69))
        peer = intent.getStringExtra("peer").orEmpty()
        web = WebView(this)
        web.setBackgroundColor(Color.rgb(247, 249, 246))
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            cacheMode = WebSettings.LOAD_NO_CACHE
            setGeolocationEnabled(false)
        }
        CookieManager.getInstance().setAcceptCookie(false)
        web.webChromeClient = object : WebChromeClient() {
            override fun onShowFileChooser(view: WebView, callback: ValueCallback<Array<Uri>>,
                params: FileChooserParams): Boolean {
                if (picker != null) return false
                val choose = Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                    .setType(if ("image/gif" in params.acceptTypes) "image/gif" else "*/*")
                    .putExtra(Intent.EXTRA_LOCAL_ONLY, true)
                    .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
                picker = callback
                try {
                    startActivityForResult(choose, 1)
                } catch (_: ActivityNotFoundException) {
                    completePicker(null)
                }
                return true
            }
        }
        if (Build.VERSION.SDK_INT >= 30) {
            if (Build.VERSION.SDK_INT < 35) {
                @Suppress("DEPRECATION")
                window.setDecorFitsSystemWindows(false)
            }
            web.setOnApplyWindowInsetsListener { view, insets ->
                val safe = insets.getInsets(WindowInsets.Type.systemBars() or
                    WindowInsets.Type.displayCutout() or WindowInsets.Type.ime())
                (view.layoutParams as ViewGroup.MarginLayoutParams).apply {
                    setMargins(safe.left, safe.top, safe.right, safe.bottom)
                    view.layoutParams = this
                }
                WindowInsets.CONSUMED
            }
        }
        setContentView(web)
        if (Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT) { back() }
        }
        val missing = mutableListOf<String>()
        if (!hasLanPermission()) missing.add(Manifest.permission.ACCESS_LOCAL_NETWORK)
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED && !preferences().getBoolean("asked", false)) {
            missing.add(Manifest.permission.POST_NOTIFICATIONS)
        }
        if (missing.isNotEmpty()) {
            asking = true
            preferences().edit().putBoolean("asked", true).apply()
            requestPermissions(missing.toTypedArray(), 2)
        }
    }

    override fun onRequestPermissionsResult(code: Int, permissions: Array<out String>, results: IntArray) {
        super.onRequestPermissionsResult(code, permissions, results)
        asking = false
        if (visible) connect()
    }

    override fun onStart() {
        super.onStart()
        visible = true
        web.onResume()
        if (!asking) connect()
    }

    private fun connect() {
        if (bound) return
        if (!hasLanPermission()) {
            AlertDialog.Builder(this).setTitle("Local network access required")
                .setMessage("Allow Nearby devices in Android settings to connect to your LAN.")
                .setPositiveButton("Settings") { _, _ ->
                    startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
                }.setNegativeButton("Close") { _, _ -> finish() }.setOnCancelListener { finish() }.show()
            return
        }
        val intent = Intent(this, LanService::class.java)
        if (preferences().getBoolean("background", true)) startForegroundService(intent)
        bound = bindService(intent, this, BIND_AUTO_CREATE)
    }

    override fun onServiceConnected(name: ComponentName, binder: IBinder) {
        val lan = (binder as LanService.LocalBinder).service
        service = lan
        lan.onLink = { url ->
            try {
                startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addCategory(Intent.CATEGORY_BROWSABLE))
            } catch (_: ActivityNotFoundException) {
                Toast.makeText(this, "No browser available", Toast.LENGTH_LONG).show()
            }
        }
        lan.onFolder = {
            selectingFolder = true
            try {
                startActivityForResult(Intent(Intent.ACTION_OPEN_DOCUMENT_TREE)
                    .putExtra(Intent.EXTRA_LOCAL_ONLY, true), 3)
            } catch (_: ActivityNotFoundException) {
                selectingFolder = false
                Toast.makeText(this, "No folder picker available", Toast.LENGTH_LONG).show()
            }
        }
        lan.onReady = { result ->
            if (result.has("error")) {
                AlertDialog.Builder(this).setTitle("Could not start LanMessenger")
                    .setMessage(result.getString("error")).setPositiveButton("Close") { _, _ -> finish() }.show()
            } else showChat(result.getString("address"))
        }
    }

    private fun openServiceNotificationSettings() {
        val channel = Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
            .putExtra(Settings.EXTRA_APP_PACKAGE, packageName)
            .putExtra(Settings.EXTRA_CHANNEL_ID, SERVICE_CHANNEL)
        val app = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
            .putExtra(Settings.EXTRA_APP_PACKAGE, packageName)
        for (target in listOf(channel, app)) {
            try {
                startActivity(target)
                return
            } catch (_: ActivityNotFoundException) {
                // Some devices expose only the app-level notification settings.
            } catch (_: SecurityException) {
                // Device policy can restrict access to a settings screen.
            }
        }
        Toast.makeText(this, "Open LanMessenger notifications in Android settings", Toast.LENGTH_LONG).show()
    }

    override fun onResume() {
        super.onResume()
        if (address.isNotEmpty()) updateServiceNotificationLabel()
    }

    private fun updateServiceNotificationLabel() {
        val manager = getSystemService(NotificationManager::class.java) ?: return
        val hidden = manager.getNotificationChannel(SERVICE_CHANNEL)?.importance == NotificationManager.IMPORTANCE_NONE
        val label = if (hidden) "Show background notification" else "Hide background notification"
        web.evaluateJavascript("document.getElementById('service-notification')?.replaceChildren(${JSONObject.quote(label)})", null)
    }

    private fun showChat(url: String) {
        if (url == address) {
            selectNotification()
            return
        }
        address = url
        val origin = Uri.parse(url)
        require(origin.scheme == "http" && origin.host == "127.0.0.1" && origin.port > 0)
        val serviceSettings = origin.buildUpon().path("/android/service-notification").fragment(null).build()
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                if (request.isForMainFrame && request.hasGesture() && request.url == serviceSettings) {
                    openServiceNotificationSettings()
                }
                return true // The WebView itself must stay on the local chat page.
            }
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                val uri = request.url
                if (uri.scheme == origin.scheme && uri.encodedAuthority == origin.encodedAuthority) return null
                return WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", emptyMap(),
                    ByteArrayInputStream(ByteArray(0)))
            }
            override fun onPageFinished(view: WebView, url: String) {
                updateServiceNotificationLabel()
                selectNotification()
            }
        }
        web.loadUrl(url)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        peer = intent.getStringExtra("peer").orEmpty()
        if (address.isNotEmpty()) selectNotification()
    }

    private fun selectNotification() {
        if (peer.matches(Regex("[0-9a-f]{64}"))) {
            web.evaluateJavascript("openConversation('$peer')", null)
            peer = ""
        }
    }

    private fun completePicker(uris: Array<Uri>?) {
        val pending = picker
        picker = null
        pending?.onReceiveValue(uris)
    }

    override fun onActivityResult(code: Int, result: Int, data: Intent?) {
        super.onActivityResult(code, result, data)
        if (code == 3) {
            selectingFolder = false
            val uri = data?.data ?: return
            if (result != RESULT_OK) return
            try {
                require(uri.authority == LOCAL_STORAGE && DocumentsContract.isTreeUri(uri))
                contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
                val tree = DocumentsContract.getTreeDocumentId(uri)
                web.evaluateJavascript("setStorageTree(${JSONObject.quote(tree)})", null)
            } catch (_: RuntimeException) {
                Toast.makeText(this, "Choose a writable folder on local device storage", Toast.LENGTH_LONG).show()
            }
            return
        }
        if (code != 1) return
        val files = mutableListOf<Uri>()
        if (result == RESULT_OK && data != null) {
            data.data?.let(files::add)
            data.clipData?.let { clip ->
                for (i in 0 until clip.itemCount) clip.getItemAt(i).uri?.let(files::add)
            }
        }
        val local = files.distinct().filter { it.scheme == "content" }
        completePicker(if (local.isEmpty()) null else local.toTypedArray())
    }

    // API 33+ uses the OnBackInvokedDispatcher registered in onCreate.
    @android.annotation.SuppressLint("GestureBackNavigation")
    @Deprecated("Used through Android 12")
    override fun onBackPressed() = back()

    private fun back() {
        web.evaluateJavascript("typeof mobileBack === 'function' && mobileBack()") {
            if (it != "true") moveTaskToBack(true)
        }
    }

    override fun onServiceDisconnected(name: ComponentName) {
        address = ""
        service = null
    }

    private fun disconnect() {
        service?.onReady = null
        service?.onLink = null
        service?.onFolder = null
        service = null
        if (bound) unbindService(this)
        bound = false
    }

    override fun onStop() {
        visible = false
        web.onPause()
        if (picker == null && !selectingFolder) disconnect()
        super.onStop()
    }

    override fun onDestroy() {
        completePicker(null)
        disconnect()
        web.destroy()
        super.onDestroy()
    }
}
