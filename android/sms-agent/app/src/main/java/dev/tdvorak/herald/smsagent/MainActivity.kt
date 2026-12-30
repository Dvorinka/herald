package dev.tdvorak.herald.smsagent

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.view.Gravity
import android.view.WindowManager
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/** One screen: paste the enrollment values, press Start, read the status. */
class MainActivity : Activity() {

    private lateinit var prefs: Prefs
    private lateinit var serverField: EditText
    private lateinit var tokenField: EditText
    private lateinit var toggleButton: Button
    private lateinit var statusView: TextView
    private val handler = Handler(Looper.getMainLooper())
    private val refreshStatus = object : Runnable {
        override fun run() {
            refresh()
            handler.postDelayed(this, 2_000)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.setFlags(WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE)
        prefs = Prefs(this)
        buildUi()
        handler.post(refreshStatus)
    }

    override fun onDestroy() {
        handler.removeCallbacks(refreshStatus)
        super.onDestroy()
    }

    private fun buildUi() {
        val pad = (16 * resources.displayMetrics.density).toInt()
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(pad, pad, pad, pad)
        }
        root.addView(TextView(this).apply {
            text = "herald SMS agent"
            textSize = 22f
            gravity = Gravity.CENTER_HORIZONTAL
        })
        root.addView(TextView(this).apply {
            text = "Paste the server URL and the device token from herald (SMS → Senders → " +
                "Add Android device), then Start. The token is shown once in herald: store " +
                "it now, it cannot be shown again."
            setPadding(0, pad / 2, 0, pad)
        })
        serverField = EditText(this).apply {
            hint = "Server URL, e.g. https://herald.example.com"
            setSingleLine(true)
            setText(prefs.serverUrl)
        }
        tokenField = EditText(this).apply {
            hint = "Device token"
            setSingleLine(true)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            setText(prefs.token)
        }
        root.addView(serverField)
        root.addView(tokenField)
        toggleButton = Button(this).apply {
            setOnClickListener { onToggle() }
        }
        root.addView(toggleButton)
        statusView = TextView(this).apply { setPadding(0, pad, 0, 0) }
        root.addView(statusView)
        root.addView(Button(this).apply {
            text = "Why does herald need the SMS permission?"
            setOnClickListener { showRationale() }
        })
        root.addView(Button(this).apply {
            text = "Open Android battery guidance"
            setOnClickListener {
                startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(BATTERY_GUIDANCE_URL)))
            }
        })
        setContentView(ScrollView(this).apply { addView(root) })
        refresh()
    }

    private fun refresh() {
        if (!::prefs.isInitialized) return
        toggleButton.text = if (prefs.running) "Stop polling" else "Start polling"
        val time = SimpleDateFormat("HH:mm:ss", Locale.US)
        statusView.text = buildString {
            appendLine(prefs.statusLine)
            appendLine("Last poll: ${prefs.lastPollAt.asTime(time)}")
            appendLine("Last job: ${prefs.lastJobAt.asTime(time)}")
            appendLine("Last heartbeat: ${prefs.lastHeartbeatAt.asTime(time)}")
            appendLine("Last inbound SMS: ${prefs.lastInboundAt.asTime(time)}")
            appendLine(
                "SMS permission: " + if (hasSmsPermission()) "granted" else "not granted",
            )
            appendLine(
                "Receive SMS permission: " + if (hasReceivePermission()) "granted" else "not granted",
            )
        }
    }

    private fun Long.asTime(format: SimpleDateFormat): String =
        if (this == 0L) "never" else format.format(Date(this))

    private fun onToggle() {
        if (prefs.running) {
            prefs.running = false
            prefs.statusLine = "Stopped"
            stopService(Intent(this, PollService::class.java))
            refresh()
            return
        }
        val url = serverField.text.toString().trim()
        if (!url.startsWith("https://")) {
            Toast.makeText(this, "The server URL must start with https://", Toast.LENGTH_LONG).show()
            return
        }
        prefs.serverUrl = url
        prefs.token = tokenField.text.toString()
        if (!prefs.configured) {
            Toast.makeText(this, "Enter the server URL and the device token first", Toast.LENGTH_LONG).show()
            return
        }
        requestPermissionsWithRationale()
    }

    private fun startPolling() {
        prefs.running = true
        prefs.statusLine = "Starting…"
        val service = Intent(this, PollService::class.java)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) startForegroundService(service) else startService(service)
        refresh()
    }

    private fun hasSmsPermission(): Boolean =
        checkSelfPermission(Manifest.permission.SEND_SMS) == PackageManager.PERMISSION_GRANTED

    private fun hasReceivePermission(): Boolean =
        checkSelfPermission(Manifest.permission.RECEIVE_SMS) == PackageManager.PERMISSION_GRANTED

    /** Explain first, then ask: the system dialog alone does not say why. */
    private fun requestPermissionsWithRationale() {
        val permissions = mutableListOf(Manifest.permission.SEND_SMS, Manifest.permission.RECEIVE_SMS)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            permissions.add(Manifest.permission.POST_NOTIFICATIONS)
        }
        AlertDialog.Builder(this)
            .setTitle("Permissions")
            .setMessage(
                "herald needs SEND_SMS to send the text messages herald queues for this " +
                    "device, and RECEIVE_SMS to report texts that arrive on this phone " +
                    "back to herald (so a STOP reply opts the sender out). It never " +
                    "requests READ_SMS and keeps no copy of your messages. It also shows " +
                    "a notification while polling runs, so Android does not silently " +
                    "kill the background service.",
            )
            .setPositiveButton("Continue") { _, _ ->
                requestPermissions(permissions.toTypedArray(), REQUEST_PERMISSIONS)
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode != REQUEST_PERMISSIONS) return
        if (hasSmsPermission() && hasReceivePermission()) {
            startPolling()
        } else {
            Toast.makeText(this, "SEND_SMS and RECEIVE_SMS are required (sending and reporting replies)", Toast.LENGTH_LONG).show()
            refresh()
        }
    }

    private fun showRationale() {
        AlertDialog.Builder(this)
            .setTitle("Why the SMS permission")
            .setMessage(
                "Android guards sending SMS behind SEND_SMS so apps cannot spend your " +
                    "credit silently, and receiving behind RECEIVE_SMS. This agent only " +
                    "sends the exact messages herald hands it over a long-poll, reports " +
                    "sent/failed back, and forwards each newly arriving text to herald " +
                    "while polling runs (so keyword replies like STOP take effect). It " +
                    "requests no READ_SMS permission: it cannot browse your message " +
                    "history. Without SEND_SMS every job is reported failed with that " +
                    "reason.\n\n" +
                    "Google's guidance: https://developer.android.com/about/versions/14/changes/sms-user-consent\n" +
                    "Battery: exempt this app from battery optimization in Android " +
                    "Settings, or some makers kill the polling service.",
            )
            .setPositiveButton("Open guidance", null)
            .setNeutralButton("Close", null)
            .show()
    }

    private companion object {
        const val REQUEST_PERMISSIONS = 7
        const val BATTERY_GUIDANCE_URL =
            "https://developer.android.com/training/monitoring-device-state/battery-monitor"
    }
}
