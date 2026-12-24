#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

// Use UTF-8 bytes in both directions. JNI modified UTF-8 corrupts some emoji.
JNIEXPORT jbyteArray JNICALL Java_app_lanmessenger_Core_call(
        JNIEnv *env, jobject self, jbyteArray input) {
    jsize length = (*env)->GetArrayLength(env, input);
    char *request = malloc(length + 1);
    if (!request) return NULL;
    (*env)->GetByteArrayRegion(env, input, 0, length, (jbyte *)request);
    request[length] = 0;
    char *response = lanCall(request);
    free(request);
    length = strlen(response);
    jbyteArray result = (*env)->NewByteArray(env, length);
    if (result) (*env)->SetByteArrayRegion(env, result, 0, length, (jbyte *)response);
    free(response);
    return result;
}
