package dev.tapit.core

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import android.webkit.WebChromeClient
import expo.modules.kotlin.viewevent.EventDispatcher
import android.webkit.MimeTypeMap
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import expo.modules.kotlin.AppContext
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition
import expo.modules.kotlin.views.ExpoView
import java.io.ByteArrayInputStream
import java.io.File

class TapitDocument : Module() {
  override fun definition() = ModuleDefinition {
    Name("TapitDocument")
    AsyncFunction("saveDownload") { source: String ->
      val context = requireNotNull(appContext.reactContext)
      require(Build.VERSION.SDK_INT >= 29)
      val uri = Uri.parse(source)
      require(uri.scheme == "file" && uri.authority.isNullOrEmpty())
      val file = File(requireNotNull(uri.path)).canonicalFile
      val base = File(context.cacheDir, "tapit-replies").canonicalFile
      require(file.parentFile?.parentFile == base && file.isFile)
      val resolver = context.contentResolver
      val attrs = ContentValues().apply {
        put(MediaStore.MediaColumns.DISPLAY_NAME, file.name)
        put(MediaStore.MediaColumns.MIME_TYPE,
          MimeTypeMap.getSingleton().getMimeTypeFromExtension(file.extension.lowercase()) ?: "application/octet-stream")
        put(MediaStore.MediaColumns.IS_PENDING, 1)
      }
      val row = requireNotNull(resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, attrs))
      try {
        val size = file.length()
        val count = file.inputStream().use { input ->
          requireNotNull(resolver.openOutputStream(row)).use { output -> input.copyTo(output) }
        }
        check(count == size)
        attrs.clear()
        attrs.put(MediaStore.MediaColumns.IS_PENDING, 0)
        check(resolver.update(row, attrs, null, null) == 1)
      } catch (err: Exception) {
        resolver.delete(row, null, null)
        throw err
      }
    }
    View(OfflineDocument::class) {
      Events("onHeight")
      Prop("document") { view: OfflineDocument, data: String -> view.display(data) }
      OnViewDestroys { view: OfflineDocument -> view.release() }
    }
  }
}

// Inline and fullscreen self-contained visualizations. The child document
// has an opaque origin, no bridge, storage, local URL access, or navigation.
class OfflineDocument(context: Context, appContext: AppContext) : ExpoView(context, appContext) {
  override val shouldUseAndroidLayout = true
  private val onHeight by EventDispatcher<Map<String, Int>>()
  private val web = WebView(context)
  private var page: String? = null
  init {
    addView(web, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
    web.settings.apply {
      allowContentAccess = false
      allowFileAccess = false
      blockNetworkLoads = true
      domStorageEnabled = false
      javaScriptCanOpenWindowsAutomatically = false
      setGeolocationEnabled(false)
      javaScriptEnabled = true
    }
    web.setBackgroundColor(android.graphics.Color.TRANSPARENT)
    web.webChromeClient = object : WebChromeClient() {
      override fun onReceivedTitle(view: WebView, title: String?) {
        val height = title?.takeIf { it.startsWith("height-") }?.substring(7)?.toIntOrNull() ?: return
        if (height in 1..1200) onHeight(mapOf("height" to height))
      }
    }
    web.webViewClient = object : WebViewClient() {
      override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
      override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
        when (request.url.scheme) {
          "data", "blob", "about" -> null
          else -> WebResourceResponse("text/plain", "utf-8", ByteArrayInputStream(byteArrayOf()))
        }
    }
    web.setDownloadListener { _, _, _, _, _ -> }
  }
  // offlinePage supplies the escaped iframe, policy and numeric size relay.
  fun display(source: String) {
    if (page == source) return
    page = source
    // Keep the HTML out of the navigation URL, including the much larger
    // escaped srcdoc. Never grant this offline document a site's origin.
    web.loadDataWithBaseURL(null, source, "text/html", "UTF-8", null)
  }
  fun release() {
    page = null
    web.stopLoading()
    removeView(web)
    web.destroy()
  }
}
