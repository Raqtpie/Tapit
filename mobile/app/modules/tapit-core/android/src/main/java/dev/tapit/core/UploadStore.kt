package dev.tapit.core

import java.io.File
import java.io.InputStream
import java.io.RandomAccessFile
import java.security.MessageDigest
import java.util.UUID

internal const val MAX_PICK = 16
internal const val UPLOAD_LIMIT = 128 * 1024 * 1024
internal const val BLOCK_SIZE = 128 * 1024
internal fun newUploadId() = UUID.randomUUID().toString().replace("-", "")

private val unsafeName = Regex("""[\p{Cc}\u2028-\u202e\u2066-\u2069/\\:*?"<>|]""")
private val mime = Regex("""[a-z0-9][a-z0-9_.+-]*/[a-z0-9][a-z0-9_.+-]*""")

private fun fileLabel(value: String): String {
  val name = value.replace(unsafeName, "_").trim().trimEnd(' ', '.').ifBlank { "file" }
  if (name.toByteArray().size <= 255) return name
  val extension = name.substringAfterLast('.', "").takeIf { it.isNotEmpty() && it.toByteArray().size <= 32 }
  val suffix = if (extension == null) "" else ".$extension"
  var end = minOf(255, name.length)
  while (name.substring(0, end).toByteArray().size + suffix.toByteArray().size > 255) end--
  if (name[end - 1].isHighSurrogate()) end--
  return name.substring(0, end).trimEnd(' ', '.') + suffix
}

internal class UploadSource(val name: String, val mediaType: String, val open: () -> InputStream)

// Only an opaque handle escapes to JS. Unlink each private temporary copy as
// soon as it is opened, so a process death also releases every draft.
internal class UploadStore : AutoCloseable {
  private val files = mutableMapOf<String, RandomAccessFile>()
  private var closed = false

  @Synchronized
  fun stage(cache: File, sources: List<UploadSource>): List<Map<String, Any>> {
    check(!closed && sources.size <= MAX_PICK)
    val added = mutableMapOf<String, RandomAccessFile>()
    var remaining = UPLOAD_LIMIT
    val buffer = ByteArray(64 * 1024)
    try {
      val staged = sources.map { source ->
        val id = newUploadId()
        val temp = File.createTempFile("tapit-upload-", ".tmp", cache)
        val file = try {
          RandomAccessFile(temp, "rw").also { added[id] = it }
        } finally {
          check(temp.delete())
        }
        val sha = MessageDigest.getInstance("SHA-256")
        source.open().use { input ->
          while (true) {
            val count = input.read(buffer)
            if (count < 0) break
            require(count in 1..remaining)
            file.write(buffer, 0, count)
            sha.update(buffer, 0, count)
            remaining -= count
          }
        }
        require(file.length() > 0)
        val type = source.mediaType.substringBefore(';').trim().lowercase()
        mapOf(
          "id" to id,
          "name" to fileLabel(source.name),
          "size" to file.length().toInt(),
          "media_type" to (type.takeIf { it.length <= 255 && mime.matches(it) } ?: "application/octet-stream"),
          "sha256" to sha.digest().joinToString("") { "%02x".format(it) }
        )
      }
      files.putAll(added)
      return staged
    } catch (e: Throwable) {
      added.values.forEach { runCatching { it.close() } }
      throw e
    }
  }

  @Synchronized
  fun read(id: String, offset: Int): ByteArray {
    val file = requireNotNull(files[id])
    val size = file.length().toInt()
    require(offset in 0 until size)
    file.seek(offset.toLong())
    return ByteArray(minOf(BLOCK_SIZE, size - offset)).also { file.readFully(it) }
  }

  @Synchronized
  fun drop(id: String) {
    files.remove(id)?.close()
  }

  @Synchronized
  override fun close() {
    closed = true
    files.values.forEach { runCatching { it.close() } }
    files.clear()
  }
}
