package dev.tapit.core

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import org.json.JSONArray
import java.net.Inet4Address

// Only the current Wi-Fi or wired network may be used for LAN. Keep
// interface addresses inside the native module. A VPN stays on the relay.
internal class NetworkPath(context: Context, private val changed: () -> Unit) {
  private val manager = context.getSystemService(ConnectivityManager::class.java)
  private fun prefixes(): List<String> = runCatching {
    val current = manager.activeNetwork ?: return emptyList()
    val caps = manager.getNetworkCapabilities(current) ?: return emptyList()
    if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN) ||
        !(caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
          caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))) return emptyList()
    manager.getLinkProperties(current)?.linkAddresses.orEmpty().mapNotNull {
      val addr = it.address as? Inet4Address ?: return@mapNotNull null
      if (addr.isSiteLocalAddress) "${addr.hostAddress}/${it.prefixLength}" else null
    }.sorted()
  }.getOrDefault(emptyList())

  fun networks() = JSONArray(prefixes())
  private var last = prefixes()
  private fun update() {
    val next = prefixes()
    if (next != last) {
      last = next
      changed()
    }
  }
  private val observer = object : ConnectivityManager.NetworkCallback() {
    override fun onLinkPropertiesChanged(network: Network, link: LinkProperties) = update()
    override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = update()
    override fun onLost(network: Network) = update()
  }
  fun start() { runCatching { manager.registerDefaultNetworkCallback(observer) } }
  fun stop() { runCatching { manager.unregisterNetworkCallback(observer) } }
}
