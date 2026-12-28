#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

// JNI modified UTF-8 strings do not round-trip supplementary Unicode. Use
// byte arrays for the entire request, including user-written messages.
JNIEXPORT jbyteArray JNICALL Java_dev_tapit_core_TapitCore_exchange(JNIEnv *env,jobject self,jbyteArray in) {
  jsize size = (*env)->GetArrayLength(env, in);
  if (size < 2 || size > (1 << 20)) return NULL;
  char *request = calloc((size_t)size+1, 1);
  if (!request) return NULL;
  (*env)->GetByteArrayRegion(env, in, 0, size, (jbyte*)request);
  char *response = tapit_call(request);
  free(request);
  if (!response) return NULL;
  size = (jsize)strlen(response);
  jbyteArray out = (*env)->NewByteArray(env, size);
  if (out) (*env)->SetByteArrayRegion(env, out, 0, size, (const jbyte*)response);
  tapit_free(response);
  return out;
}
