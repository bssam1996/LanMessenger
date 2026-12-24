package app.lanmessenger

import android.net.*
import android.os.Handler
import org.json.JSONArray
import org.json.JSONObject
import java.net.Inet4Address
import java.util.concurrent.Executors

internal object Core {
    init { System.loadLibrary("lan") }
    val lifecycle = Executors.newSingleThreadExecutor()
    private external fun call(request: ByteArray): ByteArray

    fun request(op: String, args: JSONObject = JSONObject()): JSONObject {
        val input = args.put("op", op).toString().toByteArray()
        return JSONObject(String(call(input), Charsets.UTF_8))
    }
}

// Do not require NET_CAPABILITY_INTERNET or a validated default network.
// Android can keep mobile data as default while Wi-Fi has no internet route.
internal class LocalNetworks(private val manager: ConnectivityManager) : ConnectivityManager.NetworkCallback() {
    private val addresses = mutableMapOf<Network, List<LinkAddress>>()
    private var active = false

    fun start(handler: Handler) {
        val request = NetworkRequest.Builder()
            .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
            .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        manager.registerNetworkCallback(request, this, handler)
        active = true
    }

    override fun onLinkPropertiesChanged(network: Network, properties: LinkProperties) {
        if (!active) return
        addresses[network] = properties.linkAddresses.filter { it.address is Inet4Address }
        publish()
    }

    override fun onLost(network: Network) {
        if (!active) return
        addresses.remove(network)
        publish()
    }

    private fun publish() {
        val list = JSONArray()
        addresses.forEach { (network, entries) ->
            entries.forEach {
                list.put(JSONObject().put("handle", network.networkHandle)
                    .put("cidr", "${it.address.hostAddress}/${it.prefixLength}"))
            }
        }
        Core.lifecycle.execute { Core.request("networks", JSONObject().put("addresses", list)) }
    }

    fun stop() {
        if (active) manager.unregisterNetworkCallback(this)
        active = false
    }
}
