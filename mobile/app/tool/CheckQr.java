import dev.tapit.core.QrReader;
import java.nio.file.Files;
import java.nio.file.Path;
import javax.imageio.ImageIO;

// Launch this file in source mode on a desktop JDK. No emulator is required.
class CheckQr {
  public static void main(String[] args) throws Exception {
    var base = Path.of(args[0]);
    for (int i = 0; i < 512; i++) {
      String name = String.format(java.util.Locale.ROOT, "%03d", i);
      var bitmap = ImageIO.read(base.resolve(name + ".png").toFile());
      int w = bitmap.getWidth(), h = bitmap.getHeight();
      var pixels = bitmap.getRGB(0, 0, w, h, null, 0, w);
      String result = QrReader.INSTANCE.image(w, h, pixels);
      if (!Files.readString(base.resolve(name + ".txt")).equals(result)) {
        throw new AssertionError("Mismatch in image " + name);
      }
    }
    System.out.println("512 images matched the original input");
  }
}
