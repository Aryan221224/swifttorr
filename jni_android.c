// The JNI side of the bridge between the app (Core.kt) and the Go engine. Everything crosses as
// one method name plus UTF-8 JSON bytes, both ways.
#include <android/log.h>
#include <jni.h>
#include <stdlib.h>
#include <string.h>

extern void *swtCall(char *method, void *data, int n, int *outN);

static JavaVM *g_vm;
static jclass g_core;
static jmethodID g_on;

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm, void *reserved) {
	JNIEnv *env;
	(void)reserved;
	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) return JNI_ERR;
	jclass c = (*env)->FindClass(env, "app/swifttorr/Core");
	if (!c) return JNI_ERR;
	g_core = (*env)->NewGlobalRef(env, c);
	g_on = (*env)->GetStaticMethodID(env, c, "onNative", "(Ljava/lang/String;[B)[B");
	if (!g_on) return JNI_ERR;
	g_vm = vm;
	return JNI_VERSION_1_6;
}

JNIEXPORT jbyteArray JNICALL Java_app_swifttorr_Core_nativeCall(JNIEnv *env, jclass cls, jstring method, jbyteArray arg) {
	(void)cls;
	const char *m = (*env)->GetStringUTFChars(env, method, NULL);
	if (!m) return NULL;
	jsize n = arg ? (*env)->GetArrayLength(env, arg) : 0;
	void *in = malloc(n > 0 ? n : 1);
	if (n > 0) (*env)->GetByteArrayRegion(env, arg, 0, n, in);
	int outN = 0;
	void *out = swtCall((char *)m, in, n, &outN);
	free(in);
	(*env)->ReleaseStringUTFChars(env, method, m);
	jbyteArray r = (*env)->NewByteArray(env, outN);
	if (r && outN > 0) (*env)->SetByteArrayRegion(env, r, 0, outN, out);
	free(out);
	return r;
}

void *swtBridge(const char *method, const void *data, int n, int *outN) {
	*outN = 0;
	if (!g_vm) return NULL;
	JNIEnv *env;
	int attached = 0;
	if ((*g_vm)->GetEnv(g_vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*g_vm)->AttachCurrentThread(g_vm, &env, NULL) != JNI_OK) return NULL;
		attached = 1;
	}
	void *out = NULL;
	jstring jm = (*env)->NewStringUTF(env, method);
	jbyteArray ja = (*env)->NewByteArray(env, n);
	if (jm && ja) {
		if (n > 0) (*env)->SetByteArrayRegion(env, ja, 0, n, data);
		jbyteArray r = (jbyteArray)(*env)->CallStaticObjectMethod(env, g_core, g_on, jm, ja);
		if ((*env)->ExceptionCheck(env)) {
			(*env)->ExceptionDescribe(env);
			(*env)->ExceptionClear(env);
		} else if (r) {
			*outN = (*env)->GetArrayLength(env, r);
			out = malloc(*outN > 0 ? *outN : 1);
			(*env)->GetByteArrayRegion(env, r, 0, *outN, out);
			(*env)->DeleteLocalRef(env, r);
		}
	}
	if (ja) (*env)->DeleteLocalRef(env, ja);
	if (jm) (*env)->DeleteLocalRef(env, jm);
	if (attached) (*g_vm)->DetachCurrentThread(g_vm);
	return out;
}
