package app.lullabyte

import android.content.Context

object Prefs {
    private const val CAMERA = "camera"
    private fun prefs(context: Context) = context.getSharedPreferences("lullabyte", Context.MODE_PRIVATE)

    fun camera(context: Context): String = prefs(context).getString(CAMERA, null) ?: CameraAddress.DEFAULT

    /** The default isn't stored, so it can change in a later version. */
    fun setCamera(context: Context, address: String) = prefs(context).edit().apply {
        if (address.isEmpty() || address == CameraAddress.DEFAULT) remove(CAMERA) else putString(CAMERA, address)
    }.apply()
}
