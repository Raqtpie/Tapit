package dev.tapit.core

import android.Manifest
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.util.Base64
import expo.modules.interfaces.permissions.Permissions
import expo.modules.kotlin.Promise
import expo.modules.kotlin.activityresult.AppContextActivityResultLauncher
import expo.modules.kotlin.functions.Coroutine
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

class TapitModule : Module() {
  // Go serializes requests per TLS link. Closing a link or reading local
  // metadata must not queue behind that link's network timeout.
  private val network = Executors.newFixedThreadPool(3)
  private val control = Executors.newSingleThreadExecutor()
  private val context get() = requireNotNull(appContext.reactContext)
  private val path by lazy { NetworkPath(context) { signal("onNetworkChange") } }
  private val vault by lazy { Vault(context) }
  private val invite = AtomicReference<String?>()
  private val uploads = UploadStore()
  private val picking = AtomicBoolean()
  // An SDK callback may already be queued when the bridge starts teardown.
  // Never call into the event emitter while holding the handle lock.
  private val signal: (String) -> Unit = { name ->
    if (!synchronized(handles) { disposed }) runCatching { sendEvent(name) }
    Unit
  }
  private lateinit var picker: AppContextActivityResultLauncher<Int, List<Uri>?>
  private val handles = mutableMapOf<String, String>()
  private val leaseOwner = Any()
  // Called inside synchronized(handles), never after blocking native I/O.
  private fun syncLease() {
    ConnectionLease.handlesChanged(leaseOwner, handles.isNotEmpty()) {
      if (synchronized(handles) { disposed }) null else appContext.currentActivity
    }
  }
  private var epoch = 0L
  private var disposed = false
  private fun error(code: String) = JSONObject().put("error", code)

  private fun inspect(cmd: JSONObject): JSONObject {
    invite.set(null)
    val raw = if (cmd.has("ticket")) Capture.take(cmd.getString("ticket"))
              else readInvitation(context, cmd.getString("uri"))
    if (raw == null || raw.length > 2048) return error("invalid_invite")
    val result = TapitCore.call(JSONObject().put("op","inspect").put("invite",raw))
    if (!result.has("error")) invite.set(raw)
    return result
  }

  private fun resolveDownloadDest(raw: String): String? {
    val path = if (raw.startsWith("file://")) Uri.parse(raw).path else raw
    if (path.isNullOrEmpty()) return null
    val base = File(context.cacheDir, "tapit-replies").canonicalFile
    val target = File(path).canonicalFile
    val parent = target.parentFile ?: return null
    if (!parent.path.startsWith(base.path + File.separator)) return null
    return target.path
  }

  private fun route(cmd: JSONObject): JSONObject {
    val id = cmd.optString("device")
    return when (cmd.getString("op")) {
      "list" -> synchronized(handles) { JSONObject().put("devices", vault.devices()) }
      "forget" -> {
        val removed = synchronized(handles) {
          epoch++
          val list = handles.filterValues { it == id }.keys.toList().also { for (h in it) handles.remove(h) }
          syncLease()
          vault.forget(id)
          list
        }
        removed.forEach { closeGo(it) }
        JSONObject()
      }
      "cancel" -> { invite.set(null); Capture.clear(); JSONObject() }
      "inspect" -> inspect(cmd)
      "pair" -> {
        val raw = invite.getAndSet(null) ?: return error("invalid_invite")
        val result = TapitCore.call(JSONObject().put("op","pair").put("invite",raw).put("name","Tapit Android"))
        if (result.has("error")) return result
        result.put("name",cmd.getString("name"))
        try {
          synchronized(handles) { vault.put(result.getString("device"),result) }
        } catch (_: Exception) { return error("pair_unconfirmed") }
        result.remove("record")
        result
      }
      "open" -> {
        val (generation, record) = synchronized(handles) { epoch to vault.get(id).getString("record") }
        val result = TapitCore.call(JSONObject().put("op","open").put("record",record)
          .put("prefer_lan",cmd.optBoolean("prefer_lan")).put("networks",path.networks()))
        val updated = result.remove("record") as? String
        if (result.has("handle")) {
          val h=result.getString("handle")
          val stale = synchronized(handles) {
            if (disposed || epoch != generation) true
            else {
              // A failed cache update must never discard a working connection.
              if (updated != null) runCatching {
                val stored = vault.get(id)
                if (stored.getString("record") == record) vault.put(id,stored.put("record",updated))
              }
              handles[h]=id
              syncLease()
              false
            }
          }
          if (stale) { closeGo(h); return error("offline") }
        }
        result
      }
      "request" -> {
        val h = cmd.getString("handle")
        if (!synchronized(handles) { handles.containsKey(h) }) return error("offline")
        val result = TapitCore.call(cmd)
        if (result.has("error")) close(h)
        result
      }
      "download" -> {
        val h = cmd.getString("handle")
        if (!synchronized(handles) { handles.containsKey(h) }) return error("offline")
        val dest = resolveDownloadDest(cmd.optString("dest")) ?: return JSONObject().put("file_error", "storage")
        cmd.put("dest", dest)
        val result = TapitCore.call(cmd)
        if (result.has("error")) close(h)
        result
      }
      "close" -> { close(cmd.getString("handle")); JSONObject() }
      else -> error("invalid_frame")
    }
  }

  private fun closeGo(h: String) { TapitCore.call(JSONObject().put("op","close").put("handle",h)) }
  private fun close(h: String) {
    val removed = synchronized(handles) {
      val had = handles.remove(h) != null
      if (had) syncLease()
      had
    }
    if (removed) closeGo(h)
  }

  override fun definition() = ModuleDefinition {
    Name("TapitCore")
    Events(PushInbox.ROUTE, PushInbox.TOKEN, "onNetworkChange")
    OnCreate {
      PushInbox.listen(signal)
      path.start()
    }
    AsyncFunction("pushStatus") Coroutine { requestPermission: Boolean ->
      withContext(Dispatchers.Main) {
        TapitPush.status(context, appContext.permissions, requestPermission && appContext.currentActivity != null)
      }
    }
    AsyncFunction("takePushRoute") { PushInbox.take() }
    AsyncFunction("openPushSettings") Coroutine { ->
      withContext(Dispatchers.Main) {
        val settings = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null))
        if (Build.VERSION.SDK_INT < 26 || !runCatching {
            context.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
              .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
          }.isSuccess) {
          context.startActivity(settings.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
      }
    }
    Constant("appVersion") {
      @Suppress("DEPRECATION")
      context.packageManager.getPackageInfo(context.packageName, 0).versionName.orEmpty()
    }
    AsyncFunction("requestCameraPermission") { promise: Promise ->
      Permissions.askForPermissionsWithPermissionsManager(appContext.permissions, promise, Manifest.permission.CAMERA)
    }
    View(InvitationPreview::class) { Events("onResult") }
    RegisterActivityContracts {
      picker = registerForActivityResult(UploadPicker)
    }
    AsyncFunction("newUploadId") { newUploadId() }
    AsyncFunction("pickUploads") Coroutine { ->
      check(picking.compareAndSet(false, true))
      try {
        val uris = withContext(Dispatchers.Main) { requireNotNull(picker.launch(MAX_PICK)) }
        withContext(Dispatchers.IO) {
          uploads.stage(appContext.cacheDirectory, uris.map { documentSource(context.contentResolver, it) })
        }
      } finally {
        picking.set(false)
      }
    }
    AsyncFunction("stageImage") Coroutine { uri: String, name: String, mediaType: String ->
      withContext(Dispatchers.IO) {
        val cache = appContext.cacheDirectory
        uploads.stage(cache, listOf(imageSource(cache, uri, name, mediaType))).single()
      }
    }
    AsyncFunction("uploadBlock") Coroutine { id: String, offset: Int ->
      withContext(Dispatchers.IO) { Base64.encodeToString(uploads.read(id, offset), Base64.NO_WRAP) }
    }
    AsyncFunction("dropUpload") Coroutine { id: String ->
      withContext(Dispatchers.IO) { uploads.drop(id) }
    }
    AsyncFunction("call") { raw: String, result: Promise ->
      val cmd = runCatching { JSONObject(raw) }.getOrNull()
      val worker = when (cmd?.optString("op")) {
        "open","pair","request","download" -> network
        else -> control
      }
      worker.execute {
        try { result.resolve(if (cmd==null) error("invalid_frame").toString() else route(cmd).toString()) }
        catch (_: Exception) { result.resolve(error("storage").toString()) }
      }
    }
    OnActivityEntersForeground { appContext.currentActivity?.let(ConnectionLease::resumed) }
    OnDestroy {
      val old = synchronized(handles) {
        disposed=true
        handles.keys.toList().also { handles.clear(); syncLease() }
      }
      path.stop()
      PushInbox.detach(signal)
      control.execute { old.forEach { closeGo(it) }; invite.set(null); Capture.clear(); uploads.close() }
      control.shutdown()
      network.shutdown()
    }
  }
}
