package dev.tapit.core

import android.app.Activity
import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import expo.modules.kotlin.activityresult.AppContextActivityResultContract
import java.io.File

internal object UploadPicker : AppContextActivityResultContract<Int, List<Uri>?> {
  override fun createIntent(context: Context, input: Int) = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
    addCategory(Intent.CATEGORY_OPENABLE)
    type = "*/*"
    putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
    addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
  }

  override fun parseResult(input: Int, resultCode: Int, intent: Intent?): List<Uri>? {
    if (resultCode == Activity.RESULT_CANCELED) return emptyList()
    if (resultCode != Activity.RESULT_OK || intent == null) return null
    val clip = intent.clipData
    if (clip == null) return intent.data?.let { listOf(it) }
    if (clip.itemCount !in 1..input) return null
    return List(clip.itemCount) { clip.getItemAt(it).uri ?: return null }.distinct()
  }
}

internal fun documentSource(resolver: ContentResolver, uri: Uri): UploadSource {
  require(uri.scheme == ContentResolver.SCHEME_CONTENT)
  val columns = arrayOf(OpenableColumns.DISPLAY_NAME)
  val name = resolver.query(uri, columns, null, null, null)?.use { rows ->
    val index = rows.getColumnIndex(OpenableColumns.DISPLAY_NAME)
    if (index >= 0 && rows.moveToFirst()) rows.getString(index) else null
  } ?: "file"
  return UploadSource(name, resolver.getType(uri).orEmpty()) {
    requireNotNull(resolver.openInputStream(uri))
  }
}

// expo-image-picker exports a fresh local copy for both camera and library.
internal fun imageSource(cache: File, value: String, name: String, mediaType: String): UploadSource {
  val uri = Uri.parse(value)
  require(uri.scheme == "file" && uri.authority.isNullOrEmpty())
  val file = File(requireNotNull(uri.path)).canonicalFile
  require(file.parentFile == File(cache.canonicalFile, "ImagePicker") && file.isFile)
  val inferred = MimeTypeMap.getSingleton().getMimeTypeFromExtension(file.extension.lowercase())
  val type = inferred?.takeIf { it.startsWith("image/") } ?: mediaType
  require(type.startsWith("image/", ignoreCase = true))
  return UploadSource(name.ifBlank { file.name }, type) { file.inputStream() }
}
