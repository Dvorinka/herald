package dev.tdvorak.herald.smsagent

import android.content.Context
import android.content.SharedPreferences

/** Configuration and last-activity status, persisted across process death. */
class Prefs(context: Context) {
    private val sp: SharedPreferences =
        context.applicationContext.getSharedPreferences("herald_sms_agent", Context.MODE_PRIVATE)

    var serverUrl: String
        get() = sp.getString("server_url", "") ?: ""
        set(v) = sp.edit().putString("server_url", v.trim().trimEnd('/')).apply()

    /** The one-time device token issued when the android sender was created. */
    var token: String
        get() = sp.getString("token", "") ?: ""
        set(v) = sp.edit().putString("token", v.trim()).apply()

    /** True after the user pressed Start; BootReceiver restarts polling only then. */
    var running: Boolean
        get() = sp.getBoolean("running", false)
        set(v) = sp.edit().putBoolean("running", v).apply()

    /** Interval the server last asked for via heartbeat, in seconds. */
    var minIntervalSeconds: Int
        get() = sp.getInt("min_interval_seconds", 60)
        set(v) = sp.edit().putInt("min_interval_seconds", v).apply()

    var statusLine: String
        get() = sp.getString("status_line", "Stopped") ?: "Stopped"
        set(v) = sp.edit().putString("status_line", v).apply()

    var lastPollAt: Long
        get() = sp.getLong("last_poll_at", 0L)
        set(v) = sp.edit().putLong("last_poll_at", v).apply()

    var lastJobAt: Long
        get() = sp.getLong("last_job_at", 0L)
        set(v) = sp.edit().putLong("last_job_at", v).apply()

    var lastHeartbeatAt: Long
        get() = sp.getLong("last_heartbeat_at", 0L)
        set(v) = sp.edit().putLong("last_heartbeat_at", v).apply()

    var lastInboundAt: Long
        get() = sp.getLong("last_inbound_at", 0L)
        set(v) = sp.edit().putLong("last_inbound_at", v).apply()

    val configured: Boolean get() = serverUrl.isNotBlank() && token.isNotBlank()
}
