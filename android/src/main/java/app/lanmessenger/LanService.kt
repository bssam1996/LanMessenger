package app.lanmessenger

import android.Manifest
import android.app.*
import android.content.*
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.wifi.WifiManager
import android.os.*
import android.provider.MediaStore
import android.provider.DocumentsContract
import android.widget.Toast
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors
import kotlin.concurrent.thread

internal const val SERVICE_CHANNEL = "service"
private const val MESSAGES = "messages"
private const val STOP = "app.lanmessenger.STOP"
internal const val LOCAL_STORAGE = "com.android.externalstorage.documents"

internal fun Context.hasLanPermission() = Build.VERSION.SDK_INT < 37 ||
    checkSelfPermission(Manifest.permission.ACCESS_LOCAL_NETWORK) == PackageManager.PERMISSION_GRANTED

internal fun Context.preferences() = getSharedPreferences("service", Context.MODE_PRIVATE)

class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED && context.hasLanPermission() &&
            context.preferences().getBoolean("boot", false)) {
            try {
                context.startForegroundService(Intent(context, LanService::class.java))
            } catch (_: IllegalStateException) {
                // Some devices require a user launch after boot.
            }
        }
    }
}

class LanService : Service() {
    inner class LocalBinder : Binder() { val service get() = this@LanService }
    override fun onBind(intent: Intent) = LocalBinder()

    private val main = Handler(Looper.getMainLooper())
    private val manager by lazy { getSystemService(NotificationManager::class.java)!! }
    private val networks by lazy { LocalNetworks(getSystemService(ConnectivityManager::class.java)!!) }
    private val exports = Executors.newSingleThreadExecutor()
    private var multicast: WifiManager.MulticastLock? = null
    private var events: Thread? = null
    private var foreground = false
    @Volatile private var destroyed = false
    private var ready: JSONObject? = null
    var onReady: ((JSONObject) -> Unit)? = null
        set(value) {
            field = value
            if (value != null) ready?.let(value)
        }
    var onLink: ((String) -> Unit)? = null
    var onFolder: (() -> Unit)? = null

    override fun onCreate() {
        super.onCreate()
        manager.createNotificationChannel(NotificationChannel(SERVICE_CHANNEL, "LAN service", NotificationManager.IMPORTANCE_LOW))
        manager.createNotificationChannel(NotificationChannel(MESSAGES, "Messages and requests", NotificationManager.IMPORTANCE_DEFAULT))
        Core.lifecycle.execute {
            val result = Core.request("start", JSONObject().put("dir", noBackupFilesDir.absolutePath))
            if (!result.has("error")) {
                events = thread(name = "LAN events") {
                    while (!destroyed) {
                        val event = Core.request("next")
                        if (event.optString("type") == "stop") break
                        main.post { if (!destroyed) handle(event) }
                    }
                }
            }
            main.post {
                if (destroyed) return@post
                ready = result
                if (result.has("error")) {
                    stopSelf()
                } else {
                    networks.start(main)
                    // Wi-Fi firmware can otherwise filter UDP discovery broadcasts.
                    multicast = applicationContext.getSystemService(WifiManager::class.java)
                        ?.createMulticastLock("LanMessenger.discovery")?.apply { acquire() }
                    applySettings(result.getJSONObject("settings"))
                }
                onReady?.invoke(result)
            }
        }
    }

    private fun applySettings(settings: JSONObject) {
        val android = settings.getJSONObject("android")
        val background = android.getBoolean("background")
        val tree = android.optString("tree")
        exports.execute {
            // Keep access only to the selected local tree.
            contentResolver.persistedUriPermissions.filter {
                it.uri.authority == LOCAL_STORAGE && it.isWritePermission &&
                    DocumentsContract.getTreeDocumentId(it.uri) != tree
            }.forEach {
                try {
                    contentResolver.releasePersistableUriPermission(it.uri, Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
                } catch (_: SecurityException) {
                    // The user may already have revoked the folder grant.
                }
            }
        }
        preferences().edit().putBoolean("boot", background && settings.getBoolean("startup"))
            .putBoolean("background", background).apply()
        if (!background) {
            foreground = false
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf() // Remain bound while the chat window is visible.
        } else if (onReady != null && !foreground) {
            startForegroundService(Intent(this, LanService::class.java))
        }
    }

    private fun openChat(peer: String = ""): PendingIntent {
        val intent = Intent(this, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            .putExtra("peer", peer)
        return PendingIntent.getActivity(this, peer.hashCode(), intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == STOP) {
            foreground = false
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
            return START_NOT_STICKY
        }
        val stop = PendingIntent.getService(this, 1, Intent(this, LanService::class.java).setAction(STOP),
            PendingIntent.FLAG_IMMUTABLE)
        val notice = Notification.Builder(this, SERVICE_CHANNEL)
            .setSmallIcon(R.drawable.notification).setContentTitle("LanMessenger")
            .setContentText("Listening for nearby devices on your LAN")
            .setContentIntent(openChat()).setOngoing(true).setShowWhen(false)
            .addAction(Notification.Action.Builder(null, "Stop background", stop).build()).build()
        startForeground(1, notice)
        foreground = true
        return START_STICKY
    }

    private fun handle(event: JSONObject) {
        when (event.getString("type")) {
            "settings" -> applySettings(event.getJSONObject("settings"))
            "link" -> onLink?.invoke(event.getString("url"))
            "folder" -> onFolder?.invoke()
            "notify" -> if (manager.areNotificationsEnabled()) {
                val peer = event.getString("peer")
                val notice = Notification.Builder(this, MESSAGES)
                    .setSmallIcon(R.drawable.notification)
                    .setContentTitle(event.getString("title"))
                    .setContentText(event.getString("body").take(240))
                    .setVisibility(Notification.VISIBILITY_PRIVATE)
                    .setCategory(Notification.CATEGORY_MESSAGE)
                    .setAutoCancel(true).setContentIntent(openChat(peer)).build()
                manager.notify(peer, 2, notice)
            }
            "export" -> exports.execute {
                val tree = event.getString("tree")
                val folder = event.getString("folder")
                try {
                    saveCopy(event, folder, tree)
                    if (event.getBoolean("manual")) report("Saved to " + tree.ifEmpty { "Downloads/$folder" })
                } catch (_: Exception) {
                    report("Could not save a copy. Check storage and folder access, then tap the file to retry.")
                }
            }
        }
    }

    private fun report(message: String) {
        main.post { Toast.makeText(applicationContext, message, Toast.LENGTH_LONG).show() }
    }

    private fun saveCopy(event: JSONObject, folder: String, tree: String) {
        val file = File(event.getString("path")).canonicalFile
        require(file.parentFile == File(noBackupFilesDir, "attachments").canonicalFile && file.isFile)
        if (tree.isNotEmpty()) {
            val root = DocumentsContract.buildTreeDocumentUri(LOCAL_STORAGE, tree)
            val parent = DocumentsContract.buildDocumentUriUsingTree(root, tree)
            val dest = checkNotNull(DocumentsContract.createDocument(contentResolver, parent,
                event.getString("mime").substringBefore(';'), event.getString("name")))
            try {
                checkNotNull(contentResolver.openOutputStream(dest)).use { output ->
                    file.inputStream().use { it.copyTo(output) }
                }
            } catch (e: Exception) {
                DocumentsContract.deleteDocument(contentResolver, dest)
                throw e
            }
            return
        }
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, event.getString("name"))
            put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/" + folder)
            put(MediaStore.Downloads.IS_PENDING, 1)
        }
        val uri = checkNotNull(contentResolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values))
        try {
            checkNotNull(contentResolver.openOutputStream(uri)).use { output ->
                file.inputStream().use { it.copyTo(output) }
            }
            values.clear()
            values.put(MediaStore.Downloads.IS_PENDING, 0)
            check(contentResolver.update(uri, values, null, null) == 1)
        } catch (e: Exception) {
            contentResolver.delete(uri, null, null)
            throw e
        }
    }

    override fun onDestroy() {
        destroyed = true
        networks.stop()
        multicast?.release()
        exports.shutdown()
        Core.lifecycle.execute {
            Core.request("stop")
            events?.join()
        }
        super.onDestroy()
    }
}
