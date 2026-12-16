package app.lullabyte

import android.content.Context
import android.graphics.Canvas
import android.graphics.LinearGradient
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Shader
import android.util.AttributeSet
import android.view.View
import kotlin.math.log10

/** Nursery sound level. Fills upwards, or to the right when it's wider than tall. */
class LevelMeter(context: Context, attrs: AttributeSet?) : View(context, attrs) {
    private val track = Paint().apply { color = context.getColor(R.color.meter_track) }
    private val fill = Paint()
    private val clip = Path()
    private var shownDb = FLOOR_DB

    /** Call every 50 ms with the loudest sample since the last call, 0 to 1. */
    fun setPeak(peak: Float) {
        val db = if (peak > 0) 20 * log10(peak) else FLOOR_DB
        val next = maxOf(db, shownDb - FALL_DB).coerceIn(FLOOR_DB, 0f)
        if (next != shownDb) {
            shownDb = next
            invalidate()
        }
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        val colors = intArrayOf(
            context.getColor(R.color.meter_low), context.getColor(R.color.meter_low),
            context.getColor(R.color.meter_mid), context.getColor(R.color.meter_high),
        )
        val stops = floatArrayOf(0f, 0.5f, 0.75f, 1f)
        fill.shader = if (w > h) {
            LinearGradient(0f, 0f, w.toFloat(), 0f, colors, stops, Shader.TileMode.CLAMP)
        } else {
            LinearGradient(0f, h.toFloat(), 0f, 0f, colors, stops, Shader.TileMode.CLAMP)
        }
        val r = minOf(w, h) / 2f
        clip.reset()
        clip.addRoundRect(0f, 0f, w.toFloat(), h.toFloat(), r, r, Path.Direction.CW)
    }

    override fun onDraw(canvas: Canvas) {
        val level = 1 - shownDb / FLOOR_DB
        canvas.clipPath(clip)
        canvas.drawPaint(track)
        if (width > height) {
            canvas.drawRect(0f, 0f, width * level, height.toFloat(), fill)
        } else {
            canvas.drawRect(0f, height * (1 - level), width.toFloat(), height.toFloat(), fill)
        }
    }

    private companion object {
        const val FLOOR_DB = -60f
        const val FALL_DB = 1.5f
    }
}
